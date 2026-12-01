package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/controllers"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/routers"
	"github.com/konsulin-care/konsulin-api/internal/app/drivers/sqlite"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/research"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const (
	researchRequestsPath   = "/api/v1/research/requests"
	researchWithdrawPath   = "/api/v1/research/studies/%s/withdraw"
	researchStudyID        = "study-1"
	researchUnknownStudy   = "study-unknown"
	researchPartnerParty   = "partner-party"
	researchCallerUID      = "researcher-user"
	researchCallerPatient  = "patient-user"
	researchOtherPatientID = "Patient/patient-2"
	researchOwnSubjectRef  = "Patient/" + researchCallerPatient
	researchExportID       = "export-1"
)

// researchEditor fakes the FHIR search+update seam withdrawal needs. Search
// ignores the query params on purpose so the withdrawer's client-side
// re-checks are exercised.
type researchEditor struct {
	mu       sync.Mutex
	byType   map[string][]json.RawMessage
	updates  []string
	searchEr error
}

// newResearchEditor seeds the editor with the given raw resources by type.
func newResearchEditor(resources map[string][]string) *researchEditor {
	editor := &researchEditor{byType: make(map[string][]json.RawMessage, len(resources))}
	for resourceType, raw := range resources {
		values := make([]json.RawMessage, 0, len(raw))
		for _, one := range raw {
			values = append(values, json.RawMessage(one))
		}
		editor.byType[resourceType] = values
	}
	return editor
}

// Search returns every seeded resource of the requested type.
func (e *researchEditor) Search(_ context.Context, resourceType string, _ url.Values) ([]json.RawMessage, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.searchEr != nil {
		return nil, e.searchEr
	}
	return append([]json.RawMessage(nil), e.byType[resourceType]...), nil
}

// Update records the "<type>/<id>=<status>" the withdrawer PUT.
func (e *researchEditor) Update(_ context.Context, resourceType, id string, resource json.RawMessage) (json.RawMessage, error) {
	var decoded map[string]any
	if err := json.Unmarshal(resource, &decoded); err != nil {
		return nil, err
	}
	status, _ := decoded["status"].(string)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.updates = append(e.updates, resourceType+"/"+id+"="+status)
	return resource, nil
}

// recordedUpdates returns a copy of the recorded withdrawal updates.
func (e *researchEditor) recordedUpdates() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.updates...)
}

// researchRequester fakes the ExportRequester seam: it records every request
// and answers a fixed export id unless the study is configured to fail.
type researchRequester struct {
	mu          sync.Mutex
	calls       []researchExportRequest
	failByStudy map[string]error
}

// researchExportRequest is one recorded export request.
type researchExportRequest struct {
	researcher, partner, study string
}

// RequestExport records the request and returns the canned export id.
func (r *researchRequester) RequestExport(_ context.Context, researcher, partner, study string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, researchExportRequest{researcher: researcher, partner: partner, study: study})
	if err := r.failByStudy[study]; err != nil {
		return "", err
	}
	return researchExportID, nil
}

// recordedRequests returns a copy of the recorded export requests.
func (r *researchRequester) recordedRequests() []researchExportRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]researchExportRequest(nil), r.calls...)
}

// newResearchApp mounts the real research router over the fake requester and
// the real withdrawer backed by a real SQLite store. Each subtest gets its own
// store and editor.
func newResearchApp(t *testing.T, editor *researchEditor) (*harness.App, *researchRequester, *sqlite.ResearchStore) {
	t.Helper()
	store, err := sqlite.OpenResearchStore(t.TempDir())
	require.NoError(t, err, "the research store must open")
	t.Cleanup(func() { _ = store.Close() })

	requester := &researchRequester{}
	app := harness.NewApp(t, harness.WithIdentity(constvars.KonsulinRoleResearcher, testkit.Identity{
		UserID:     researchCallerUID,
		Roles:      []string{constvars.KonsulinRoleResearcher},
		ActiveRole: constvars.KonsulinRoleResearcher,
	}))
	ctrl := controllers.NewResearchController(zap.NewNop(),
		research.NewWithdrawer(editor, store), requester, nil)
	router := chi.NewRouter()
	routers.SetupRoutes(router, app.Config, zap.NewNop(), app.Middlewares, routers.Controllers{
		Research: ctrl,
		Gateway:  app.Gateway,
	})
	app.Router = router
	return app, requester, store
}

// researchSeedRow inserts one derived research row for the given subject.
func researchSeedRow(t *testing.T, store *sqlite.ResearchStore, id, subjectRef string) {
	t.Helper()
	err := store.Insert(context.Background(), sqlite.ResearchResource{
		ID:           id,
		ResourceType: constvars.ResourceObservation,
		SourceID:     id,
		PartyID:      "own-party",
		SubjectRef:   subjectRef,
		StudyID:      researchStudyID,
		ConsentState: "granted",
		Payload:      `{"resourceType":"Observation"}`,
		CreatedAt:    time.Now().UTC(),
	})
	require.NoError(t, err, "seeding %s must succeed", id)
}

// researchSuccessData extracts the success envelope's data value.
func researchSuccessData(t *testing.T, body any) any {
	t.Helper()
	envelope, ok := body.(map[string]any)
	require.True(t, ok, "response must decode to an envelope, got: %v", body)
	require.Equal(t, true, envelope["success"], "response must report success=true, body: %v", body)
	return envelope["data"]
}

// TestResearchRequestsContract covers the research databank HTTP surface: a
// Researcher creates an export request, the listing route fails closed while no
// listing store is wired, a Patient withdrawal removes participation so later
// exports exclude the patient, and a role without permission and an unknown
// study are rejected.
func TestResearchRequestsContract(t *testing.T) {
	t.Parallel()

	harness.Scenario(t,
		"the research databank HTTP surface: a Researcher creates an export request, the listing route fails closed while no listing store is wired, a Patient withdrawal removes participation so later exports exclude the patient, and a role without permission and an unknown study are rejected",
		"an export request answers 202 and echoes the partner export id with exactly one recorded request | the listing route fails closed with 503 | withdrawal answers 200 and marks only the caller's ResearchSubject and research Consent with later exports excluding the patient | a role without permission is forbidden and an unknown study is rejected")

	t.Run("researcher creates and lists export requests", func(t *testing.T) {
		t.Parallel()
		harness.Scenario(t, "researcher creates and lists export requests",
			"the export request answers 202 and echoes the partner export id | exactly one request is recorded with the session uid, partner and study | the listing route fails closed with 503 and an error envelope")
		app, requester, _ := newResearchApp(t, newResearchEditor(nil))
		researcher := app.As(constvars.KonsulinRoleResearcher)

		status, _, body := researcher.Do(http.MethodPost, researchRequestsPath,
			[]byte(`{"partner":"`+researchPartnerParty+`","study":"`+researchStudyID+`"}`))
		require.Equal(t, http.StatusAccepted, status, "an export request must answer 202, body: %v", body)
		assert.Equal(t, researchExportID, researchSuccessData(t, body), "the partner export id must be echoed")
		require.Len(t, requester.recordedRequests(), 1, "exactly one export request must be recorded")
		assert.Equal(t, researchCallerUID, requester.recordedRequests()[0].researcher,
			"the researcher identity defaults to the session uid")
		assert.Equal(t, researchPartnerParty, requester.recordedRequests()[0].partner)
		assert.Equal(t, researchStudyID, requester.recordedRequests()[0].study)

		// The listing route has no request-listing store yet, so it must fail
		// closed rather than answer a fabricated or empty list.
		status, _, body = researcher.Do(http.MethodGet, researchRequestsPath, nil)
		assert.Equal(t, http.StatusServiceUnavailable, status,
			"listing must fail closed until a listing store exists, body: %v", body)
		assertErrorEnvelope(t, status, body)
	})

	t.Run("withdrawal removes participation and later exports exclude the patient", func(t *testing.T) {
		t.Parallel()
		harness.Scenario(t, "withdrawal removes participation and later exports exclude the patient",
			"withdrawal answers 200 with the withdrawn message | the caller's ResearchSubject and research Consent are updated and no other patient's or non-research resource is touched | the study rows no longer include the withdrawn patient")
		editor := newResearchEditor(map[string][]string{
			constvars.ResourceResearchSubject: {
				`{"resourceType":"ResearchSubject","id":"rs-own","status":"on-study",` +
					`"individual":{"reference":"` + researchOwnSubjectRef + `"},` +
					`"study":{"reference":"ResearchStudy/` + researchStudyID + `"}}`,
				`{"resourceType":"ResearchSubject","id":"rs-other","status":"on-study",` +
					`"individual":{"reference":"` + researchOtherPatientID + `"},` +
					`"study":{"reference":"ResearchStudy/` + researchStudyID + `"}}`,
			},
			constvars.ResourceConsent: {
				`{"resourceType":"Consent","id":"consent-own","status":"active",` +
					`"patient":{"reference":"` + researchOwnSubjectRef + `"},` +
					`"category":[{"coding":[{"code":"research"}]}]}`,
				`{"resourceType":"Consent","id":"consent-treatment","status":"active",` +
					`"patient":{"reference":"` + researchOwnSubjectRef + `"},` +
					`"category":[{"coding":[{"code":"treatment"}]}]}`,
			},
		})
		app, _, store := newResearchApp(t, editor)
		researchSeedRow(t, store, "row-own", researchOwnSubjectRef)
		researchSeedRow(t, store, "row-other", researchOtherPatientID)

		status, _, body := app.As(constvars.KonsulinRolePatient).Do(http.MethodPost,
			fmt.Sprintf(researchWithdrawPath, researchStudyID), nil)
		require.Equal(t, http.StatusOK, status, "withdrawal must answer 200, body: %v", body)
		assert.Nil(t, researchSuccessData(t, body), "withdrawal carries no data payload")
		envelope, ok := body.(map[string]any)
		require.True(t, ok, "withdrawal must decode to an envelope, got: %v", body)
		assert.Equal(t, "withdrawn", envelope["message"], "withdrawal must report the outcome")

		updates := editor.recordedUpdates()
		assert.Contains(t, updates, "ResearchSubject/rs-own=withdrawn",
			"the caller's ResearchSubject must be marked withdrawn")
		assert.NotContains(t, updates, "ResearchSubject/rs-other=withdrawn",
			"another patient's ResearchSubject must never be touched")
		assert.Contains(t, updates, "Consent/consent-own=inactive",
			"the research Consent must be marked inactive")
		assert.NotContains(t, updates, "Consent/consent-treatment=inactive",
			"a non-research Consent must never be touched")

		rows, err := store.ListByStudy(context.Background(), researchStudyID)
		require.NoError(t, err, "the study rows must list")
		for _, row := range rows {
			assert.NotEqual(t, researchOwnSubjectRef, row.SubjectRef,
				"later exports must exclude the withdrawn patient")
		}
		assert.Len(t, rows, 1, "only the other patient's derived row may survive")
	})

	t.Run("role without permission and unknown study rejected", func(t *testing.T) {
		t.Parallel()
		harness.Scenario(t, "role without permission and unknown study rejected",
			"a role without permission is forbidden with an error envelope | an unknown study is rejected with an error envelope")
		app, requester, _ := newResearchApp(t, newResearchEditor(nil))
		requester.failByStudy = map[string]error{
			researchUnknownStudy: fmt.Errorf("research: export request failed"),
		}

		tests := []struct {
			name, role, method, path string
			body                     []byte
			want                     int
		}{
			{"patient cannot create an export request", constvars.KonsulinRolePatient, http.MethodPost, researchRequestsPath, []byte(`{"partner":"` + researchPartnerParty + `","study":"` + researchStudyID + `"}`), http.StatusForbidden},
			{"patient cannot list export requests", constvars.KonsulinRolePatient, http.MethodGet, researchRequestsPath, nil, http.StatusForbidden},
			{"guest cannot withdraw from a study", constvars.KonsulinRoleGuest, http.MethodPost, fmt.Sprintf(researchWithdrawPath, researchStudyID), nil, http.StatusForbidden},
			{"researcher cannot export an unknown study", constvars.KonsulinRoleResearcher, http.MethodPost, researchRequestsPath, []byte(`{"partner":"` + researchPartnerParty + `","study":"` + researchUnknownStudy + `"}`), http.StatusInternalServerError},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				harness.Scenario(t, tt.name,
					fmt.Sprintf("the request is rejected with status %d and an error envelope", tt.want))
				status, _, body := app.As(tt.role).Do(tt.method, tt.path, tt.body)
				assert.Equal(t, tt.want, status, "request must be rejected, body: %v", body)
				assertErrorEnvelope(t, status, body)
			})
		}
	})
}
