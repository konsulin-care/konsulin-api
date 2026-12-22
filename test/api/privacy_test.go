package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/privacy"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const (
	privacyPurgePath          = "/api/v1/privacy/purge"
	privacyOwnedPatientID     = "patient-1"
	privacyOtherPatientID     = "patient-2"
	privacyOwnedObservations  = 150
	privacyPurgeBatchSize     = 100
	privacyFhirRoot           = "/fhir"
	privacyPurgeScenarioEnv   = "KONSULIN_TEST_PRIVACY_PURGE_SCENARIO"
	privacyStabilisingDelay   = 100 * time.Millisecond
	privacyTransactionPath    = "/fhir"
	privacyObservationIDFmt   = "owned-observation-%03d"
	privacyOtherObservationID = "other-observation-%d"
)

// TestPrivacyPurge covers paging and shell stripping, cross-patient isolation,
// a mid-batch upstream failure and an unauthenticated purge. Each scenario runs
// in a child process so the process-wide purge client binds to its own Blaze.
func TestPrivacyPurge(t *testing.T) {
	harness.Scenario(t,
		"paging and shell stripping, cross-patient isolation, a mid-batch upstream failure and an unauthenticated purge",
		"150 owned resources are deleted in two pages with the Patient stripped to a shell | another patient's resources survive | a mid-batch failure is reported without stripping the Patient | an unauthenticated purge is rejected without touching Blaze")
	scenarios := map[string]func(*testing.T){
		"success":         privacyPurgeSuccessScenario,
		"isolation":       privacyPurgeIsolationScenario,
		"failure":         privacyPurgeFailureScenario,
		"unauthenticated": privacyPurgeUnauthenticatedScenario,
	}
	criteria := map[string]string{
		"success":         "status is 200 with success=true | 150 owned resources are deleted in batches of 100 and 50, following _offset=100 | no other-patient resource is deleted | the Patient shell is inactive without PII",
		"isolation":       "status is 200 | no owned resource is deleted | another patient's three Observations survive",
		"failure":         "status is 500 with an error envelope | two delete batches are attempted | the Patient is not stripped to a shell",
		"unauthenticated": "status is 401 or 403 with an error envelope | no request reaches Blaze",
	}
	if name := os.Getenv(privacyPurgeScenarioEnv); name != "" {
		scenario, ok := scenarios[name]
		require.True(t, ok, "unknown privacy purge scenario %q", name)
		scenario(t)
		return
	}
	t.Parallel()
	for name := range scenarios {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, name, criteria[name])
			cmd := exec.Command(os.Args[0], "-test.run=^TestPrivacyPurge$")
			cmd.Env = append(os.Environ(), privacyPurgeScenarioEnv+"="+name, "APP_DATA_DIR="+t.TempDir())
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s scenario failed:\n%s", name, out)
		})
	}
}

func privacyPurgeSuccessScenario(t *testing.T) {
	app, blaze := privacyApp(t)
	privacySeedObservations(blaze, privacyOwnedObservations, privacyObservationIDFmt, privacyOwnedPatientID)
	privacySeedObservations(blaze, 3, privacyOtherObservationID, privacyOtherPatientID)
	privacyResetAndDelay(blaze)

	stop := privacyAfterFirstBatch(t, blaze, func() {
		privacyFailSearches(blaze, http.StatusOK, map[string]any{"resourceType": "Bundle", "type": "searchset", "entry": []any{}})
	})
	defer stop()

	status, _, body := app.As(constvars.KonsulinRolePatient).Do(http.MethodDelete, privacyPurgePath, nil)
	require.Equal(t, http.StatusOK, status, "purge must succeed, body: %v", body)
	envelope, ok := body.(map[string]any)
	require.True(t, ok, "body must decode to an envelope object: %v", body)
	assert.Equal(t, true, envelope["success"], "purge must report success=true")

	requests := blaze.Requests()
	firstBatch := privacyFirstBatchIndex(t, requests)
	privacyAssertNextLinkFollowed(t, requests[:firstBatch])

	batches := privacyDeleteBatches(t, requests)
	require.Len(t, batches, 2, "150 resources must be deleted in two batches")
	assert.Len(t, batches[0], privacyPurgeBatchSize, "the first batch must carry exactly 100 deletes")
	assert.Len(t, batches[1], privacyOwnedObservations-privacyPurgeBatchSize,
		"the second batch must carry the remainder")
	deleted := 0
	for _, batch := range batches {
		deleted += len(batch)
		for _, target := range batch {
			assert.NotContains(t, target, "other-observation", "another patient's resource must never be deleted")
		}
	}
	assert.Equal(t, privacyOwnedObservations, deleted, "every owned resource must be deleted")

	shell := privacyAssertPatientShell(t, requests)
	assert.Equal(t, false, shell["active"], "the Patient shell must be inactive")
	assert.NotContains(t, shell, "name", "the Patient shell must not keep PII")
}

func privacyPurgeIsolationScenario(t *testing.T) {
	app, blaze := privacyApp(t)
	privacySeedObservations(blaze, 3, privacyOtherObservationID, privacyOtherPatientID)
	privacyResetAndDelay(blaze)

	status, _, body := app.As(constvars.KonsulinRolePatient).Do(http.MethodDelete, privacyPurgePath, nil)
	require.Equal(t, http.StatusOK, status, "an empty purge must succeed, body: %v", body)
	assert.Empty(t, privacyDeleteBatches(t, blaze.Requests()), "no owned resource may be deleted")

	for i := 0; i < 3; i++ {
		id := fmt.Sprintf(privacyOtherObservationID, i)
		resp, err := http.Get(blaze.URL() + privacyFhirRoot + "/Observation/" + id)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode, "another patient's %s must survive", id)
	}
}

func privacyPurgeFailureScenario(t *testing.T) {
	app, blaze := privacyApp(t)
	privacySeedObservations(blaze, privacyPurgeBatchSize+1, privacyObservationIDFmt, privacyOwnedPatientID)
	privacyResetAndDelay(blaze)

	stop := privacyAfterFirstBatch(t, blaze, func() {
		outcome := map[string]any{"resourceType": "OperationOutcome", "issue": []any{map[string]any{"severity": "error", "code": "exception"}}}
		blaze.Fail(privacyTransactionPath, http.StatusInternalServerError, outcome)
	})
	defer stop()

	status, _, body := app.As(constvars.KonsulinRolePatient).Do(http.MethodDelete, privacyPurgePath, nil)
	require.Equal(t, http.StatusInternalServerError, status, "a mid-batch failure must be reported, body: %v", body)
	assertErrorEnvelope(t, status, body)
	assert.Len(t, privacyDeleteBatches(t, blaze.Requests()), 2, "the failing second batch must be attempted")
	assert.False(t, privacyHasRequest(blaze.Requests(), http.MethodPut, "/fhir/Patient/"+privacyOwnedPatientID),
		"a failed purge must not strip the Patient to a shell")
}

func privacyPurgeUnauthenticatedScenario(t *testing.T) {
	app, blaze := privacyApp(t)
	privacyResetAndDelay(blaze)

	status, _, body := app.As().Do(http.MethodDelete, privacyPurgePath, nil)
	assert.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, status,
		"an unauthenticated purge must be rejected, body: %v", body)
	assertErrorEnvelope(t, status, body)
	assert.Empty(t, blaze.Requests(), "a rejected purge must not touch Blaze")
}

func privacyApp(t *testing.T) (*harness.App, *blazefake.Server) {
	t.Helper()
	blaze := blazefake.NewStrict(t)
	blaze.Seed(map[string]any{
		"resourceType": constvars.ResourcePatient,
		"id":           privacyOwnedPatientID,
		"active":       true,
		"name":         []any{map[string]any{"family": "Purge Family"}},
	})
	// Bind the process-wide purge client before the harness boots so its FHIR
	// base URL keeps the trailing slash production config provides.
	privacy.NewPurgeFhirClient(blaze.URL()+"/fhir/", zap.NewNop())
	return harness.NewApp(t, harness.WithBlaze(blaze)), blaze
}

func privacySeedObservations(blaze *blazefake.Server, count int, idFormat, patientID string) {
	for i := 0; i < count; i++ {
		blaze.Seed(privacyObservation(fmt.Sprintf(idFormat, i), patientID))
	}
}

func privacyObservation(id, patientID string) map[string]any {
	return map[string]any{
		"resourceType": constvars.ResourceObservation,
		"id":           id,
		"status":       "final",
		"subject":      map[string]any{"reference": constvars.FHIRRefPrefixPatient + patientID},
	}
}

func privacyResetAndDelay(blaze *blazefake.Server) {
	blaze.ResetRequests()
	blaze.Delay(privacyStabilisingDelay)
}

func privacyAfterFirstBatch(t *testing.T, blaze *blazefake.Server, action func()) func() {
	t.Helper()
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if privacyHasRequest(blaze.Requests(), http.MethodPost, privacyTransactionPath) {
					action()
					return
				}
			}
		}
	}()
	return func() { close(done) }
}

func privacyFailSearches(blaze *blazefake.Server, status int, outcome any) {
	for _, rule := range constvars.PurgeRules {
		blaze.Fail(privacyFhirRoot+"/"+rule.ResourceType, status, outcome)
	}
}

func privacyHasRequest(requests []blazefake.Recorded, method, path string) bool {
	for _, req := range requests {
		if req.Method == method && req.Path == path {
			return true
		}
	}
	return false
}

func privacyFirstBatchIndex(t *testing.T, requests []blazefake.Recorded) int {
	t.Helper()
	for i, req := range requests {
		if req.Method == http.MethodPost && req.Path == privacyTransactionPath {
			return i
		}
	}
	t.Fatal("purge never posted a delete batch")
	return -1
}

func privacyAssertNextLinkFollowed(t *testing.T, beforeBatch []blazefake.Recorded) {
	t.Helper()
	pages := 0
	sawOffset := false
	for _, req := range beforeBatch {
		if req.Method != http.MethodGet || req.Path != "/fhir/"+constvars.ResourceObservation {
			continue
		}
		if req.Query.Get("subject") != constvars.FHIRRefPrefixPatient+privacyOwnedPatientID {
			continue
		}
		pages++
		if req.Query.Get("_offset") == "100" {
			sawOffset = true
		}
	}
	assert.Equal(t, 2, pages, "the 150-resource search must be fetched in two pages")
	assert.True(t, sawOffset, "the second search page must be requested through _offset=100")
}

func privacyDeleteBatches(t *testing.T, requests []blazefake.Recorded) [][]string {
	t.Helper()
	batches := make([][]string, 0)
	for _, req := range requests {
		if req.Method != http.MethodPost || req.Path != privacyTransactionPath {
			continue
		}
		var bundle struct {
			Type  string `json:"type"`
			Entry []struct {
				Request struct {
					Method string `json:"method"`
					URL    string `json:"url"`
				} `json:"request"`
			} `json:"entry"`
		}
		require.NoError(t, json.Unmarshal(req.Body, &bundle), "batch body must be JSON")
		assert.Equal(t, "batch", bundle.Type, "delete batches must be FHIR batch bundles")
		urls := make([]string, 0, len(bundle.Entry))
		for _, entry := range bundle.Entry {
			assert.Equal(t, http.MethodDelete, entry.Request.Method, "every batch entry must be a DELETE")
			urls = append(urls, entry.Request.URL)
		}
		assert.LessOrEqual(t, len(urls), privacyPurgeBatchSize, "a delete batch must never exceed 100 entries")
		batches = append(batches, urls)
	}
	return batches
}

func privacyAssertPatientShell(t *testing.T, requests []blazefake.Recorded) map[string]any {
	var putBody []byte
	for _, req := range requests {
		if req.Method == http.MethodPut && req.Path == "/fhir/Patient/"+privacyOwnedPatientID {
			putBody = req.Body
		}
	}
	require.NotNil(t, putBody, "purge must PUT the stripped Patient shell")
	var shell map[string]any
	require.NoError(t, json.Unmarshal(putBody, &shell), "shell body must be JSON")
	assert.Equal(t, constvars.ResourcePatient, shell["resourceType"])
	assert.Equal(t, privacyOwnedPatientID, shell["id"])
	allowed := map[string]bool{"resourceType": true, "id": true, "meta": true, "active": true}
	for key := range shell {
		assert.True(t, allowed[key], "shell field %q must not be present", key)
	}
	return shell
}
