package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/controllers"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/routers"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const (
	referralSendPath     = "/api/v1/referrals"
	referralIncomingPath = "/api/v1/referrals/incoming"
	referralReceivePath  = "/api/v1/federation/referrals"
	referralTaskOne      = "task-1"
	referralTaskTwo      = "task-2"
	referralTaskAccepted = "task-accepted"
	referralTaskRejected = "task-rejected"
	referralTaskUnknown  = "task-missing"
	referralPatientID    = "patient-1"
	referralTicket       = "ks-approval+referral-ticket"
	referralSealed       = "sealed.referral.envelope"
)

// referralWorkflow fakes the ReferralUsecase seam: it records send/receive and
// models the incoming Task state machine. The router, middleware chain and
// Casbin policy mounted over it are the real harness ones.
type referralWorkflow struct {
	mu       sync.Mutex
	sent     []referralSend
	received []referralReceive
	statuses map[string]string
}

// referralSend is one recorded outgoing referral.
type referralSend struct {
	caller, patientID, recipient, purpose, serviceReq string
}

// referralReceive is one recorded inbound referral.
type referralReceive struct {
	ticket, sealed string
}

// newReferralWorkflow builds the fake over the given Task statuses.
func newReferralWorkflow(statuses map[string]string) *referralWorkflow {
	copied := make(map[string]string, len(statuses))
	for id, status := range statuses {
		copied[id] = status
	}
	return &referralWorkflow{statuses: copied}
}

// SendReferral records the outgoing referral and returns its Task id.
func (f *referralWorkflow) SendReferral(_ context.Context, caller, patientID, recipient string, serviceRequest json.RawMessage, purpose string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, referralSend{caller, patientID, recipient, purpose, string(serviceRequest)})
	return "task-sent", nil
}

// ReceiveReferral records the ticket and envelope and returns its Task id.
func (f *referralWorkflow) ReceiveReferral(_ context.Context, ticket, sealed string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.received = append(f.received, referralReceive{ticket, sealed})
	f.statuses["task-received"] = "requested"
	return "task-received", nil
}

// Confirm accepts one requested Task and returns its ServiceRequest id.
func (f *referralWorkflow) Confirm(_ context.Context, taskID, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.transition(taskID, "accepted"); err != nil {
		return "", err
	}
	return "sr-" + taskID, nil
}

// Reject rejects one requested Task.
func (f *referralWorkflow) Reject(_ context.Context, taskID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.transition(taskID, "rejected")
}

// transition enforces requested -> next and rejects unknown ids.
func (f *referralWorkflow) transition(taskID, next string) error {
	status, ok := f.statuses[taskID]
	if !ok {
		return fmt.Errorf("referrals: task %q not found", taskID)
	}
	if status != "requested" {
		return fmt.Errorf("referrals: task %q is not awaiting confirmation", taskID)
	}
	f.statuses[taskID] = next
	return nil
}

// ListIncoming lists every requested Task with the seeded candidate.
func (f *referralWorkflow) ListIncoming(context.Context) ([]controllers.IncomingReferral, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rows := make([]controllers.IncomingReferral, 0, len(f.statuses))
	for id, status := range f.statuses {
		if status == "requested" {
			rows = append(rows, controllers.IncomingReferral{
				TaskID: id, Status: status, Candidates: []string{"Patient/" + referralPatientID},
			})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].TaskID < rows[j].TaskID })
	return rows, nil
}

// newReferralApp mounts the real referral router over the fake usecase while
// keeping the harness middleware chain, Casbin policy and enrolled gateway.
func newReferralApp(t *testing.T, workflow *referralWorkflow) *harness.App {
	t.Helper()
	app := harness.NewApp(t,
		harness.WithIdentity(constvars.KonsulinRoleClinicAdmin, testkit.Identity{
			UserID:     "clinic-admin-user",
			Roles:      []string{constvars.KonsulinRoleClinicAdmin},
			ActiveRole: constvars.KonsulinRoleClinicAdmin,
		}),
	)
	router := chi.NewRouter()
	routers.SetupRoutes(router, app.Config, zap.NewNop(), app.Middlewares, routers.Controllers{
		Referral: controllers.NewReferralController(zap.NewNop(), workflow),
		Gateway:  app.Gateway,
	})
	app.Router = router
	return app
}

// referralData extracts the success envelope's data object.
func referralData(t *testing.T, body any) map[string]any {
	t.Helper()
	envelope, ok := body.(map[string]any)
	require.True(t, ok, "response must decode to an envelope, got: %v", body)
	require.Equal(t, true, envelope["success"], "response must report success=true, body: %v", body)
	data, ok := envelope["data"].(map[string]any)
	require.True(t, ok, "success envelope must carry a data object, got: %v", body)
	return data
}

// incomingTaskIDs extracts the task ids of an inbox response.
func incomingTaskIDs(t *testing.T, body any) []string {
	t.Helper()
	envelope, ok := body.(map[string]any)
	require.True(t, ok, "inbox must decode to an envelope, got: %v", body)
	require.Equal(t, true, envelope["success"], "inbox must report success=true, body: %v", body)
	rows, ok := envelope["data"].([]any)
	require.True(t, ok, "inbox data must be an array, got: %v", body)
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		entry, ok := row.(map[string]any)
		require.True(t, ok, "inbox row must be an object, got: %v", row)
		id, _ := entry["taskId"].(string)
		ids = append(ids, id)
	}
	return ids
}

// TestReferralWorkflowContract asserts a Clinic Admin sends a referral, the
// inbox lists incoming Tasks, and authorized roles confirm and reject them.
func TestReferralWorkflowContract(t *testing.T) {
	t.Parallel()

	harness.Scenario(t,
		"a Clinic Admin sends a referral, the inbox lists incoming Tasks, and authorized roles confirm and reject them",
		"send answers 202 and records exactly one outgoing referral with its patient, recipient, purpose and ServiceRequest | receive answers 202 and records exactly one inbound referral with its ticket and envelope | the inbox lists the requested and received Tasks | confirm answers 200 with the confirmed ServiceRequest id | reject answers 200 with the Task id | decided referrals leave the inbox")

	workflow := newReferralWorkflow(map[string]string{
		referralTaskOne: "requested", referralTaskTwo: "requested",
	})
	app := newReferralApp(t, workflow)
	admin := app.As(constvars.KonsulinRoleClinicAdmin)
	practitioner := app.As(constvars.KonsulinRolePractitioner)

	sendBody := []byte(`{"patientId":"` + referralPatientID +
		`","recipient":"partner-party","purpose":"cardiology-handoff",` +
		`"serviceRequest":{"resourceType":"ServiceRequest","id":"sr-out-1"}}`)
	status, _, response := admin.Do(http.MethodPost, referralSendPath, sendBody)
	require.Equal(t, http.StatusAccepted, status, "send must answer 202, body: %v", response)
	assert.Equal(t, "task-sent", referralData(t, response)["taskId"], "send must echo the Task id")
	require.Len(t, workflow.sent, 1, "exactly one outgoing referral must be recorded")
	assert.Equal(t, referralPatientID, workflow.sent[0].patientID)
	assert.Equal(t, "partner-party", workflow.sent[0].recipient)
	assert.Equal(t, "cardiology-handoff", workflow.sent[0].purpose)
	assert.Contains(t, workflow.sent[0].serviceReq, "sr-out-1")

	receiveBody := []byte(`{"payload":"` + referralSealed + `"}`)
	receiveClient := app.As().WithHeader("Authorization", "Bearer "+referralTicket)
	status, _, response = receiveClient.Do(http.MethodPost, referralReceivePath, receiveBody)
	require.Equal(t, http.StatusAccepted, status, "receive must answer 202, body: %v", response)
	assert.Equal(t, "task-received", referralData(t, response)["taskId"], "receive must echo the Task id")
	require.Len(t, workflow.received, 1, "exactly one inbound referral must be recorded")
	assert.Equal(t, referralTicket, workflow.received[0].ticket)
	assert.Equal(t, referralSealed, workflow.received[0].sealed)

	status, _, response = admin.Do(http.MethodGet, referralIncomingPath, nil)
	require.Equal(t, http.StatusOK, status, "inbox must answer 200, body: %v", response)
	ids := incomingTaskIDs(t, response)
	assert.Contains(t, ids, referralTaskOne, "the inbox must list the requested Task")
	assert.Contains(t, ids, "task-received", "the inbox must list the received Task")

	confirmBody := []byte(`{"patientId":"` + referralPatientID + `"}`)
	status, _, response = practitioner.Do(http.MethodPost,
		referralIncomingPath+"/"+referralTaskOne+"/confirm", confirmBody)
	require.Equal(t, http.StatusOK, status, "confirm must answer 200, body: %v", response)
	assert.Equal(t, "sr-"+referralTaskOne, referralData(t, response)["serviceRequestId"])

	status, _, response = practitioner.Do(http.MethodPost,
		referralIncomingPath+"/"+referralTaskTwo+"/reject", nil)
	require.Equal(t, http.StatusOK, status, "reject must answer 200, body: %v", response)
	assert.Equal(t, referralTaskTwo, referralData(t, response)["taskId"])

	status, _, response = admin.Do(http.MethodGet, referralIncomingPath, nil)
	require.Equal(t, http.StatusOK, status, "inbox must answer 200, body: %v", response)
	ids = incomingTaskIDs(t, response)
	assert.NotContains(t, ids, referralTaskOne, "a confirmed referral must leave the inbox")
	assert.NotContains(t, ids, referralTaskTwo, "a rejected referral must leave the inbox")
}

// TestReferralRejections asserts an invalid state transition and an unknown
// referral id are rejected without changing any Task.
func TestReferralRejections(t *testing.T) {
	t.Parallel()

	harness.Scenario(t,
		"an invalid state transition and an unknown referral id are rejected without changing any Task",
		"every rejected transition returns a non-200 error envelope | no decided or unknown task appears in the inbox")

	workflow := newReferralWorkflow(map[string]string{
		referralTaskAccepted: "accepted", referralTaskRejected: "rejected",
	})
	app := newReferralApp(t, workflow)
	identity := constvars.KonsulinRoleClinicAdmin
	confirmBody := []byte(`{"patientId":"` + referralPatientID + `"}`)

	tests := []struct {
		name, path string
		body       []byte
	}{
		{"confirm accepted", referralIncomingPath + "/" + referralTaskAccepted + "/confirm", confirmBody},
		{"reject accepted", referralIncomingPath + "/" + referralTaskAccepted + "/reject", nil},
		{"confirm rejected", referralIncomingPath + "/" + referralTaskRejected + "/confirm", confirmBody},
		{"reject unknown", referralIncomingPath + "/" + referralTaskUnknown + "/reject", nil},
		{"confirm unknown", referralIncomingPath + "/" + referralTaskUnknown + "/confirm", confirmBody},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			harness.Scenario(t, tt.name,
				"the transition is rejected with an error envelope and a non-200 status")
			status, _, body := app.As(identity).Do(http.MethodPost, tt.path, tt.body)
			assertErrorEnvelope(t, status, body)
			assert.NotEqual(t, http.StatusOK, status, "%s must be rejected", tt.name)
		})
	}

	status, _, body := app.As(identity).Do(http.MethodGet, referralIncomingPath, nil)
	require.Equal(t, http.StatusOK, status, "inbox must answer 200, body: %v", body)
	assert.Empty(t, incomingTaskIDs(t, body), "no decided or unknown task may appear")
}

// TestReferralRoleWithoutPolicyDenied asserts a role with no referral policy
// entry is denied on every session route and never reaches the usecase.
func TestReferralRoleWithoutPolicyDenied(t *testing.T) {
	t.Parallel()

	harness.Scenario(t,
		"a role with no referral policy entry is denied on every session route and never reaches the usecase",
		"every route returns 403 with an error envelope | no referral is sent or received")

	workflow := newReferralWorkflow(map[string]string{referralTaskOne: "requested"})
	app := newReferralApp(t, workflow)

	routes := []struct {
		name, method, path string
		body               []byte
	}{
		{"send", http.MethodPost, referralSendPath, []byte(`{"patientId":"` + referralPatientID + `","recipient":"partner-party","purpose":"cardiology-handoff","serviceRequest":{}}`)},
		{"incoming", http.MethodGet, referralIncomingPath, nil},
		{"confirm", http.MethodPost, referralIncomingPath + "/" + referralTaskOne + "/confirm", []byte(`{"patientId":"` + referralPatientID + `"}`)},
		{"reject", http.MethodPost, referralIncomingPath + "/" + referralTaskOne + "/reject", nil},
	}
	for _, route := range routes {
		t.Run(route.name, func(t *testing.T) {
			harness.Scenario(t, route.name,
				"the route returns 403 with an error envelope for the role without the policy entry")
			status, _, body := app.As(constvars.KonsulinRolePatient).Do(route.method, route.path, route.body)
			require.Equal(t, http.StatusForbidden, status,
				"%s must be forbidden for a role without the policy entry, body: %v", route.name, body)
			assertErrorEnvelope(t, status, body)
		})
	}
	assert.Empty(t, workflow.sent, "a denied role must not reach SendReferral")
	assert.Empty(t, workflow.received, "a denied role must not reach ReceiveReferral")
}
