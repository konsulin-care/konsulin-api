package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit"
	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	scheduleUnavailablePath        = "/api/v1/schedule/unavailable"
	scheduleUnavailableIsolatedEnv = "KONSULIN_TEST_SCHEDULE_UNAVAILABLE_ISOLATED"
	schedulePractitionerID         = "practitioner-1"
	scheduleOtherPractitionerID    = "practitioner-2"
	scheduleAdminPractitionerID    = "schedule-admin-practitioner"
	scheduleAdminUID               = "schedule-admin-user"
	scheduleRoleID                 = "schedule-role-1"
	scheduleOtherRoleID            = "schedule-role-other"
	scheduleManagedRoleID          = "schedule-role-managed"
	scheduleAdminRoleID            = "schedule-admin-role"
	scheduleManagedOrgID           = "schedule-org-managed"
	scheduleOtherOrgID             = "schedule-org-other"
	scheduleFreeSlotID             = "schedule-slot-free"
	scheduleBusySlotID             = "schedule-slot-busy"
	scheduleAllDayDate             = "2030-07-15"
	scheduleWindowStart            = "2030-07-15T00:00:00+07:00"
	scheduleWindowEnd              = "2030-07-16T00:00:00+07:00"
	scheduleReason                 = "Annual leave"
)

// TestScheduleUnavailableContract asserts POST /schedule/unavailable creates
// unavailable slots, rejects overlapping and past windows, and enforces scope.
func TestScheduleUnavailableContract(t *testing.T) {
	harness.Scenario(t,
		"POST /schedule/unavailable creates unavailable slots, rejects overlapping and past windows, and enforces scope",
		"creation returns 201 with one transaction bundle that deletes, creates and updates | scope denials return 403 without writes | past, inverted and overlapping windows are rejected without writes")
	if os.Getenv(scheduleUnavailableIsolatedEnv) == "1" {
		runScheduleUnavailableScenario(t)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestScheduleUnavailableContract$")
	cmd.Env = append(os.Environ(), scheduleUnavailableIsolatedEnv+"=1")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "isolated schedule scenario failed:\n%s", out)
}

func runScheduleUnavailableScenario(t *testing.T) {
	app := harness.NewApp(t,
		harness.WithBlaze(scheduleUnavailableBlaze(t)),
		harness.WithIdentity(constvars.KonsulinRoleClinicAdmin, testkit.Identity{
			UserID:     scheduleAdminUID,
			Roles:      []string{constvars.KonsulinRoleClinicAdmin},
			ActiveRole: constvars.KonsulinRoleClinicAdmin,
		}),
		harness.WithPractitionerID(scheduleAdminUID, scheduleAdminPractitionerID),
	)

	t.Run("creates unavailable slots through one transaction", func(t *testing.T) {
		harness.Scenario(t,
			"creates unavailable slots through one transaction",
			"status is 201 with success=true | exactly one transaction bundle deletes the free slot, creates a busy-unavailable slot for the all-day window and updates the role notAvailable")
		app.Blaze.ResetRequests()
		app.Blaze.Fail("/fhir/Slot", http.StatusOK, scheduleSearchBundle(
			scheduleSlot(scheduleFreeSlotID, "free", "2030-07-15T09:00:00+07:00", "2030-07-15T10:00:00+07:00"),
		))

		status, _, body := app.As(constvars.KonsulinRolePractitioner).Do(
			http.MethodPost, scheduleUnavailablePath,
			scheduleBody(t, scheduleRoleID, true, scheduleAllDayDate, "", ""),
		)
		require.Equal(t, http.StatusCreated, status, "creation must succeed, body: %v", body)
		assert.Equal(t, true, scheduleEnvelope(t, body)["success"], "creation must report success=true")

		posts := transactionPosts(app)
		require.Len(t, posts, 1, "creation must post exactly one transaction bundle")
		bundle := scheduleBundleFrom(t, posts[0].Body)
		require.Len(t, bundle.Entry, 3, "the transaction must delete, create and update")

		bundle.entry(t, http.MethodDelete, "Slot/"+scheduleFreeSlotID)
		create := bundle.entry(t, http.MethodPost, constvars.ResourceSlot)
		assert.Equal(t, constvars.ResourceSlot, create.Resource["resourceType"])
		assert.Equal(t, "busy-unavailable", create.Resource["status"])
		assert.Equal(t, scheduleWindowStart, create.Resource["start"])
		assert.Equal(t, scheduleWindowEnd, create.Resource["end"])
		assert.Equal(t, scheduleReason, create.Resource["comment"])
		assert.Equal(t, "Schedule/schedule-1", referenceOf(t, create.Resource, "schedule"))

		role := bundle.entry(t, http.MethodPut, constvars.ResourcePractitionerRole+"/"+scheduleRoleID)
		assert.Equal(t, constvars.ResourcePractitionerRole, role.Resource["resourceType"])
		assert.Equal(t, "Practitioner/"+schedulePractitionerID, referenceOf(t, role.Resource, "practitioner"))
		scheduleAssertNotAvailable(t, role.Resource)
	})

	scopes := []struct {
		name     string
		identity string
		roleID   string
		status   int
	}{
		{name: "practitioner cannot change another practitioner's schedule", identity: constvars.KonsulinRolePractitioner, roleID: scheduleOtherRoleID, status: http.StatusForbidden},
		{name: "clinic admin is limited to their organization", identity: constvars.KonsulinRoleClinicAdmin, roleID: scheduleOtherRoleID, status: http.StatusForbidden},
		{name: "clinic admin may change a managed role", identity: constvars.KonsulinRoleClinicAdmin, roleID: scheduleManagedRoleID, status: http.StatusCreated},
	}
	for _, scope := range scopes {
		t.Run(scope.name, func(t *testing.T) {
			criteria := fmt.Sprintf("status is %d", scope.status)
			if scope.status == http.StatusForbidden {
				criteria += " with an error envelope | no transaction is posted to Blaze"
			}
			harness.Scenario(t, scope.name, criteria)
			app.Blaze.ResetRequests()
			status, _, body := app.As(scope.identity).Do(
				http.MethodPost, scheduleUnavailablePath,
				scheduleBody(t, scope.roleID, true, "2030-07-16", "", ""),
			)
			require.Equal(t, scope.status, status, "%s, body: %v", scope.name, body)
			if scope.status == http.StatusForbidden {
				assertErrorEnvelope(t, status, body)
				assert.Empty(t, transactionPosts(app), "a denied request must not write to Blaze")
			}
		})
	}

	t.Run("past and inverted windows are rejected", func(t *testing.T) {
		harness.Scenario(t,
			"past and inverted windows are rejected",
			"status is 400 with an error envelope | no transaction is posted to Blaze")
		app.Blaze.ResetRequests()
		status, _, body := app.As(constvars.KonsulinRolePractitioner).Do(
			http.MethodPost, scheduleUnavailablePath,
			scheduleBody(t, scheduleRoleID, false, "",
				"2020-01-01T10:00:00+07:00", "2020-01-01T09:00:00+07:00"),
		)
		require.Equal(t, http.StatusBadRequest, status, "a past inverted window must be rejected, body: %v", body)
		assertErrorEnvelope(t, status, body)
		assert.Empty(t, transactionPosts(app), "a rejected window must not write to Blaze")
	})

	t.Run("overlapping booked windows are rejected", func(t *testing.T) {
		harness.Scenario(t,
			"overlapping booked windows are rejected",
			"status is 409 with an error envelope | no transaction is posted to Blaze")
		app.Blaze.ResetRequests()
		app.Blaze.Fail("/fhir/Slot", http.StatusOK, scheduleSearchBundle(
			scheduleSlot(scheduleBusySlotID, "busy", scheduleWindowStart, scheduleWindowEnd),
		))
		status, _, body := app.As(constvars.KonsulinRolePractitioner).Do(
			http.MethodPost, scheduleUnavailablePath,
			scheduleBody(t, scheduleRoleID, true, scheduleAllDayDate, "", ""),
		)
		require.Equal(t, http.StatusConflict, status, "a booked overlap must conflict, body: %v", body)
		assertErrorEnvelope(t, status, body)
		assert.Empty(t, transactionPosts(app), "a conflicted request must not write to Blaze")
	})
}

func scheduleUnavailableBlaze(t *testing.T) *blazefake.Server {
	t.Helper()
	server := blazefake.NewStrict(t)
	server.Seed(schedulePractitioner(schedulePractitionerID, "practitioner-user"))
	server.Seed(schedulePractitioner(scheduleOtherPractitionerID, "other-practitioner-user"))
	server.Seed(schedulePractitioner(scheduleAdminPractitionerID, scheduleAdminUID))
	server.Seed(scheduleRole(scheduleRoleID, schedulePractitionerID, scheduleManagedOrgID))
	server.Seed(scheduleRole(scheduleOtherRoleID, scheduleOtherPractitionerID, scheduleOtherOrgID))
	server.Seed(scheduleRole(scheduleManagedRoleID, scheduleOtherPractitionerID, scheduleManagedOrgID))
	server.Seed(map[string]any{
		"resourceType": constvars.ResourcePractitionerRole,
		"id":           scheduleAdminRoleID,
		"practitioner": map[string]any{"reference": "Practitioner/" + scheduleAdminPractitionerID},
		"organization": map[string]any{"reference": "Organization/" + scheduleManagedOrgID},
		"code": []any{map[string]any{
			"coding": []any{map[string]any{"code": constvars.FhirPractitionerRoleCodeAdministrativeStaff}},
		}},
	})
	server.Seed(scheduleResource("schedule-1", scheduleRoleID))
	server.Seed(scheduleResource("schedule-managed", scheduleManagedRoleID))
	return server
}

func schedulePractitioner(id, uid string) map[string]any {
	return map[string]any{
		"resourceType": constvars.ResourcePractitioner,
		"id":           id,
		"identifier": []any{map[string]any{
			"system": constvars.FhirSupertokenSystemIdentifier,
			"value":  uid,
		}},
	}
}

func scheduleRole(id, practitionerID, organizationID string) map[string]any {
	return map[string]any{
		"resourceType": constvars.ResourcePractitionerRole,
		"id":           id,
		"active":       true,
		"practitioner": map[string]any{"reference": "Practitioner/" + practitionerID},
		"organization": map[string]any{"reference": "Organization/" + organizationID},
		"period":       map[string]any{"start": "2030-01-01T00:00:00+07:00"},
	}
}

func scheduleResource(id, roleID string) map[string]any {
	return map[string]any{
		"resourceType": constvars.ResourceSchedule,
		"id":           id,
		"actor":        []any{map[string]any{"reference": constvars.ResourcePractitionerRole + "/" + roleID}},
	}
}

func scheduleBody(t *testing.T, roleID string, allDay bool, date, from, to string) []byte {
	t.Helper()
	payload := map[string]any{
		"practitionerRoleIds": []string{roleID},
		"reason":              scheduleReason,
		"allDay":              allDay,
		"setStatus":           "busy-unavailable",
	}
	if date != "" {
		payload["date"] = date
	}
	if from != "" {
		payload["from"] = from
	}
	if to != "" {
		payload["to"] = to
	}
	body, err := json.Marshal(payload)
	require.NoError(t, err, "schedule payload must marshal")
	return body
}

func scheduleSearchBundle(resources ...map[string]any) map[string]any {
	entries := make([]any, 0, len(resources))
	for _, resource := range resources {
		entries = append(entries, map[string]any{"resource": resource})
	}
	return map[string]any{"resourceType": "Bundle", "type": "searchset", "entry": entries}
}

func scheduleSlot(id, status, start, end string) map[string]any {
	return map[string]any{
		"resourceType": constvars.ResourceSlot,
		"id":           id,
		"schedule":     map[string]any{"reference": "Schedule/schedule-1"},
		"status":       status,
		"start":        start,
		"end":          end,
	}
}

func scheduleEnvelope(t *testing.T, body any) map[string]any {
	t.Helper()
	envelope, ok := body.(map[string]any)
	require.True(t, ok, "response must decode to an envelope, got: %v", body)
	return envelope
}

type scheduleBundle struct {
	Entry []scheduleBundleEntry `json:"entry"`
	Type  string                `json:"type"`
}

type scheduleBundleEntry struct {
	Request struct {
		Method string `json:"method"`
		URL    string `json:"url"`
	} `json:"request"`
	Resource map[string]any `json:"resource"`
}

func scheduleBundleFrom(t *testing.T, body []byte) scheduleBundle {
	t.Helper()
	var bundle scheduleBundle
	require.NoError(t, json.Unmarshal(body, &bundle), "transaction bundle must be JSON: %s", body)
	assert.Equal(t, "transaction", bundle.Type, "the request must post a transaction Bundle")
	return bundle
}

func (b scheduleBundle) entry(t *testing.T, method, url string) scheduleBundleEntry {
	t.Helper()
	for _, entry := range b.Entry {
		if entry.Request.Method == method && entry.Request.URL == url {
			return entry
		}
	}
	require.FailNow(t, "transaction bundle has no matching entry", "%s %s", method, url)
	return scheduleBundleEntry{}
}

func referenceOf(t *testing.T, resource map[string]any, field string) string {
	t.Helper()
	ref, ok := resource[field].(map[string]any)
	require.True(t, ok, "resource must carry a %s reference: %v", field, resource)
	value, _ := ref["reference"].(string)
	return value
}

func scheduleAssertNotAvailable(t *testing.T, resource map[string]any) {
	t.Helper()
	entries, ok := resource["notAvailable"].([]any)
	require.True(t, ok, "the PractitionerRole must carry notAvailable: %v", resource)
	require.NotEmpty(t, entries, "the PractitionerRole must record the unavailability")
	entry, _ := entries[0].(map[string]any)
	assert.Equal(t, "Manual unavailability indicated by Practitioner/"+schedulePractitionerID, entry["description"])
	during, _ := entry["during"].(map[string]any)
	assert.Equal(t, scheduleWindowStart, during["start"])
	assert.Equal(t, scheduleWindowEnd, during["end"])
}
