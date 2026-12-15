package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/middlewares"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// proxyFHIRMIME is the media type the bridge forces on both directions.
	proxyFHIRMIME = "application/fhir+json"
	// proxyQuestionnairePath is a Guest-readable FHIR search path.
	proxyQuestionnairePath = "/fhir/Questionnaire"
	// proxyQuestionnaireQuery is the raw query the bridge must forward verbatim.
	proxyQuestionnaireQuery = "_count=7&status=active"
	// proxyOrganizationPath is a Superadmin-writable FHIR type path.
	proxyOrganizationPath = "/fhir/Organization"
	// proxyOrganizationID is the Organization instance id used by write cases.
	proxyOrganizationID = "org-1"
	// proxyClientMIME is the media type a client sends to prove forcing.
	proxyClientMIME = "application/json"
)

// proxyOrganizationBody is a valid Organization payload for POST.
const proxyOrganizationBody = `{"resourceType":"Organization","name":"Forward Clinic"}`

// proxyOrganizationUpdateBody is the PUT payload: FHIR R4 requires the body id
// to match the id in the URL.
const proxyOrganizationUpdateBody = `{"resourceType":"Organization","id":"org-1","name":"Forward Clinic"}`

// fhirForwardCase is one forwarded request scenario for TestFHIRProxyForwardsRequest.
type fhirForwardCase struct {
	name       string
	method     string
	path       string
	body       []byte
	superadmin bool
	wantStatus int
}

// TestFHIRProxyForwardsRequest asserts the /fhir bridge forwards method, path,
// raw query and body to the fake Blaze verbatim while forcing the FHIR media
// types: Accept on every request and Content-Type on POST and PUT writes.
func TestFHIRProxyForwardsRequest(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"the /fhir bridge forwards method, path, raw query and body to the fake Blaze verbatim while forcing the FHIR media types",
		"the proxied request returns the wanted status | exactly one upstream request is made | method, path and raw query are forwarded verbatim | Accept is forced on every request and Content-Type on writes | the request body is forwarded")

	tests := []fhirForwardCase{
		{
			name:       "GET forwards method path and raw query",
			method:     http.MethodGet,
			path:       proxyQuestionnairePath + "?" + proxyQuestionnaireQuery,
			wantStatus: http.StatusOK,
		},
		{
			name:       "POST forces FHIR media types",
			method:     http.MethodPost,
			path:       proxyOrganizationPath,
			body:       []byte(proxyOrganizationBody),
			superadmin: true,
			wantStatus: http.StatusCreated,
		},
		{
			name:       "PUT forces FHIR media types",
			method:     http.MethodPut,
			path:       proxyOrganizationPath + "/" + proxyOrganizationID,
			body:       []byte(proxyOrganizationUpdateBody),
			superadmin: true,
			wantStatus: http.StatusCreated,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			runFHIRProxyForwardCase(t, tt)
		})
	}
}

// forwardCriteria builds the scenario criteria for one forward case.
// Parameters: tt is the forward case.
// Returns: the scenario criteria string.
func forwardCriteria(tt fhirForwardCase) string {
	criteria := fmt.Sprintf("%s reaches Blaze verbatim with status %d | Accept is forced to %s", tt.method, tt.wantStatus, proxyFHIRMIME)
	if tt.method != http.MethodGet {
		criteria += fmt.Sprintf(" | Content-Type is forced to %s", proxyFHIRMIME)
	}
	if tt.body != nil {
		criteria += " | the request body is forwarded verbatim"
	}
	return criteria
}

// runFHIRProxyForwardCase executes one forward case and asserts the upstream
// request matches it.
// Parameters: t is the owning subtest, tt is the forward case.
func runFHIRProxyForwardCase(t *testing.T, tt fhirForwardCase) {
	t.Helper()
	harness.Scenario(t, tt.name, forwardCriteria(tt))
	app := harness.NewApp(t)
	request := app.As().WithHeader("Accept", proxyClientMIME)
	if tt.superadmin {
		request = request.WithHeader(middlewares.HeaderAPIKey, app.Config.App.SuperadminAPIKey)
	}

	status, _, body := request.Do(tt.method, tt.path, tt.body)
	require.Equal(t, tt.wantStatus, status, "proxied request must succeed, body: %v", body)

	recorded := app.Blaze.Requests()
	require.Len(t, recorded, 1, "exactly one upstream request must be made")
	assertForwardedRequest(t, tt, recorded[0])
}

// assertForwardedRequest asserts the recorded upstream request matches the
// forward case verbatim, including forced FHIR media types.
// Parameters: t is the owning subtest, tt is the forward case, upstream is
// the recorded Blaze request.
func assertForwardedRequest(t *testing.T, tt fhirForwardCase, upstream blazefake.Recorded) {
	t.Helper()
	assert.Equal(t, tt.method, upstream.Method, "bridge must forward the method verbatim")
	assert.Equal(t, upstreamPath(t, tt.path), upstream.Path, "bridge must forward the path verbatim")
	assert.Equal(t, upstreamQuery(t, tt.path), upstream.Query, "bridge must forward the raw query verbatim")
	assert.Equal(t, proxyFHIRMIME, upstream.Header.Get("Accept"),
		"bridge must force the FHIR Accept media type")
	if tt.method != http.MethodGet {
		assert.Equal(t, proxyFHIRMIME, upstream.Header.Get("Content-Type"),
			"bridge must force the FHIR Content-Type on %s", tt.method)
	}
	if tt.body != nil {
		assert.JSONEq(t, string(tt.body), string(upstream.Body), "bridge must forward the request body")
	}
}

// TestFHIRProxyForcesPATCHContentType asserts the bridge also forces the FHIR
// media types on PATCH, which no RBAC policy grants and is therefore exercised
// on the bridge handler itself.
func TestFHIRProxyForcesPATCHContentType(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"the bridge forces the FHIR media types on PATCH even though no RBAC policy grants it",
		"the upstream PATCH rejection is mapped to 405 | exactly one upstream request is made | Accept and Content-Type are forced to the FHIR media type | the PATCH body is forwarded")

	app := harness.NewApp(t)
	payload := []byte(proxyOrganizationBody)
	status, _, body := doBridge(t, app, http.MethodPatch, proxyOrganizationPath+"/"+proxyOrganizationID, payload)
	assert.Equal(t, http.StatusMethodNotAllowed, status, "upstream PATCH rejection must be mapped, body: %v", body)

	recorded := app.Blaze.Requests()
	require.Len(t, recorded, 1, "exactly one upstream request must be made")
	upstream := recorded[0]
	assert.Equal(t, http.MethodPatch, upstream.Method, "bridge must forward the PATCH method")
	assert.Equal(t, proxyFHIRMIME, upstream.Header.Get("Accept"), "bridge must force Accept on PATCH")
	assert.Equal(t, proxyFHIRMIME, upstream.Header.Get("Content-Type"), "bridge must force Content-Type on PATCH")
	assert.JSONEq(t, string(payload), string(upstream.Body), "bridge must forward the PATCH body")
}

// TestFHIRProxyRejectsUnsafePaths asserts paths containing ".." or a leading
// slash after the mount prefix are rejected with the error envelope and never
// reach the upstream Blaze server.
func TestFHIRProxyRejectsUnsafePaths(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"paths containing .. or a leading slash after the mount prefix are rejected with the error envelope and never reach the upstream Blaze server",
		"each unsafe path returns 500 with an error envelope | no request reaches Blaze")

	paths := []string{
		"/fhir/../Patient",
		"/fhir/Patient/../Organization",
		"/fhir//Patient",
	}

	for _, path := range paths {
		path := path
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, path,
				"unsafe path is rejected with 500 and an error envelope | it never reaches Blaze")
			app := harness.NewApp(t)

			status, _, body := doBridge(t, app, http.MethodGet, path, nil)
			assert.Equal(t, http.StatusInternalServerError, status,
				"unsafe path %q must be rejected, body: %v", path, body)
			assertErrorEnvelope(t, status, body)
			assert.Empty(t, app.Blaze.Requests(), "rejected path %q must not reach Blaze", path)
		})
	}
}

// TestFHIRProxyMapsUpstreamErrors asserts an upstream status of 400 or above is
// mapped to the standard error envelope, carrying the upstream OperationOutcome
// diagnostics as the client message.
func TestFHIRProxyMapsUpstreamErrors(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"an upstream status of 400 or above is mapped to the standard error envelope carrying the upstream OperationOutcome diagnostics as the client message",
		"the upstream status is mapped unchanged | the response is an error envelope | the message carries the OperationOutcome diagnostics | the request reaches Blaze once")

	tests := []struct {
		name        string
		status      int
		code        string
		diagnostics string
	}{
		{name: "not found", status: http.StatusNotFound, code: "not-found", diagnostics: "Resource `Questionnaire/missing` was not found."},
		{name: "bad request", status: http.StatusBadRequest, code: "invalid", diagnostics: "Invalid search parameter `_count`."},
		{name: "server error", status: http.StatusInternalServerError, code: "exception", diagnostics: "Upstream Blaze failed to process the search."},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, tt.name, fmt.Sprintf("upstream status %d is mapped unchanged | the envelope carries the OperationOutcome diagnostics %q | the request reaches Blaze once", tt.status, tt.diagnostics))
			app := harness.NewApp(t)
			app.Blaze.Fail("Questionnaire", tt.status, proxyOutcome(tt.code, tt.diagnostics))

			status, _, body := app.As().Do(http.MethodGet, proxyQuestionnairePath+"?_count=1", nil)
			require.Equal(t, tt.status, status, "upstream status must be mapped unchanged, body: %v", body)
			assertErrorEnvelope(t, status, body)

			envelope, ok := body.(map[string]any)
			require.True(t, ok, "error response must decode to an envelope, got: %v", body)
			message, _ := envelope["message"].(string)
			assert.Contains(t, message, tt.diagnostics,
				"error envelope must carry the OperationOutcome diagnostics")
			assert.Contains(t, message, "OperationOutcome",
				"error envelope message must be the upstream OperationOutcome")
			assert.Len(t, app.Blaze.Requests(), 1, "the failing request must reach Blaze")
		})
	}
}

// doBridge serves one request through the real bridge handler, bypassing the
// router so unsupported methods and unsafe paths can be exercised directly.
// Parameters: t is the owning test, app the harness app, method and path the
// request target, body the raw request body.
// Returns: the status code, the response headers and the decoded body.
func doBridge(t *testing.T, app *harness.App, method, path string, body []byte) (int, http.Header, any) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), constvars.CONTEXT_RAW_BODY, body))
	recorder := httptest.NewRecorder()
	app.Middlewares.Bridge(app.Blaze.URL()+"/fhir").ServeHTTP(recorder, req)

	var decoded any
	if raw := recorder.Body.Bytes(); len(raw) > 0 {
		if err := json.Unmarshal(raw, &decoded); err != nil {
			decoded = string(raw)
		}
	}
	return recorder.Code, recorder.Header(), decoded
}

// upstreamPath returns the path part of a request target without its query.
// Parameters: t is the owning test, target the full request target.
// Returns: the parsed path.
func upstreamPath(t *testing.T, target string) string {
	t.Helper()
	parsed, err := url.Parse(target)
	require.NoError(t, err, "request target %q must parse", target)
	return parsed.Path
}

// upstreamQuery returns the parsed query of a request target.
// Parameters: t is the owning test, target the full request target.
// Returns: the parsed query values.
func upstreamQuery(t *testing.T, target string) url.Values {
	t.Helper()
	parsed, err := url.Parse(target)
	require.NoError(t, err, "request target %q must parse", target)
	return parsed.Query()
}

// proxyOutcome builds an OperationOutcome with one issue.
// Parameters: code is the issue code, diagnostics the human-readable text.
// Returns: the OperationOutcome value.
func proxyOutcome(code, diagnostics string) map[string]any {
	return map[string]any{
		"resourceType": "OperationOutcome",
		"issue": []any{
			map[string]any{"severity": "error", "code": code, "diagnostics": diagnostics},
		},
	}
}
