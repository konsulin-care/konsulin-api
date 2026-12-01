package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/middlewares"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

const (
	// securityMagicLinkPath is the key-protected auth route used as the auth
	// scenario.
	securityMagicLinkPath = "/api/v1/auth/magiclink"
	// securityFHIRPath is a writable FHIR route used as the proxy scenario.
	securityFHIRPath = "/fhir/Observation"
	// securityPurgePath is the privacy route used as the purge scenario.
	securityPurgePath = "/api/v1/privacy/purge"
	// securityEmail is the address that must never reach a log entry.
	securityEmail = "security-leak@example.test"
	// securityIdentifier is the FHIR identifier that must never reach a log.
	securityIdentifier = "security-identifier-secret"
	// securityAuthorization is the bearer token that must never reach a log.
	securityAuthorization = "security-authorization-secret"
	// securityBody is the request-body marker that must never reach a log.
	securityBody = "security-request-body-secret"
	// securityUpstreamSecret is the upstream body marker that must never be
	// echoed by a 5xx response.
	securityUpstreamSecret = "security-upstream-body-secret"
)

// securityScenario is one request shape whose secrets must stay out of logs.
type securityScenario struct {
	name     string
	method   string
	path     string
	identity string
	body     string
	apiKey   bool
}

// TestSecurityLogsNeverExposeRequestSecrets asserts that the real router and
// middleware chain, with a zap observer logger injected, never writes an email,
// a FHIR identifier, an Authorization header or a request body into the logs
// during auth, FHIR and purge scenarios.
func TestSecurityLogsNeverExposeRequestSecrets(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"the real router and middleware chain never logs a request secret",
		"the auth, FHIR and purge scenarios all respond | no captured log entry carries the email, FHIR identifier, Authorization header or request body | no access-log field records a body or credential")

	scenarios := []securityScenario{
		{
			name:   "auth magic link",
			method: http.MethodPost,
			path:   securityMagicLinkPath,
			body:   `{"email":"` + securityEmail + `","roles":[]}`,
			apiKey: true,
		},
		{
			name:     "fhir proxy",
			method:   http.MethodPost,
			path:     securityFHIRPath,
			identity: constvars.KonsulinRolePatient,
			body: `{"resourceType":"Observation","status":"final",` +
				`"identifier":[{"value":"` + securityIdentifier + `"}],` +
				`"note":[{"text":"` + securityBody + `"}]}`,
		},
		{
			name:     "privacy purge",
			method:   http.MethodDelete,
			path:     securityPurgePath,
			identity: constvars.KonsulinRoleGuest,
			body:     `{"reason":"` + securityBody + `"}`,
		},
	}

	for _, scenario := range scenarios {
		scenario := scenario
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, scenario.name,
				"the scenario responds | no captured log entry carries the email, FHIR identifier, Authorization header or request body | no access-log field records a body or credential")

			app, logs := securityApp(t)
			request := app.As(scenario.identity).
				WithHeader(constvars.HeaderAuthorization, "Bearer "+securityAuthorization)
			if scenario.apiKey {
				request = request.WithHeader(middlewares.HeaderAPIKey, app.Config.App.SuperadminAPIKey)
			}

			status, _, _ := request.Do(scenario.method, scenario.path, []byte(scenario.body))
			require.NotZero(t, status, "the scenario must produce a response")

			assertLogsHideSecrets(t, logs)
		})
	}
}

// TestSecurityAccessLogsRecordMetadataOnly asserts the access log records the
// method, path and status of a request while omitting the request body and the
// Authorization header.
func TestSecurityAccessLogsRecordMetadataOnly(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"the access log records metadata only",
		"the access log records method POST, path /api/v1/auth/magiclink and status 200 | no log entry carries the email, Authorization header or request body")

	app, logs := securityApp(t)
	body := `{"email":"` + securityEmail + `","roles":[]}`
	status, _, _ := app.As().
		WithHeader(constvars.HeaderAuthorization, "Bearer "+securityAuthorization).
		WithHeader(middlewares.HeaderAPIKey, app.Config.App.SuperadminAPIKey).
		Do(http.MethodPost, securityMagicLinkPath, []byte(body))
	require.Equal(t, http.StatusOK, status, "the magic-link request must succeed")

	completed := logs.FilterMessage("API request completed").All()
	require.NotEmpty(t, completed, "the access logger must record a completed request")
	entry := completed[len(completed)-1]
	fields := entry.ContextMap()

	assert.Equal(t, http.MethodPost, fields[constvars.LoggingMethodKey],
		"access log must record the request method")
	assert.Equal(t, securityMagicLinkPath, fields[constvars.LoggingEndpointKey],
		"access log must record the request path")
	assert.Equal(t, int64(http.StatusOK), fields[constvars.LoggingStatusCodeKey],
		"access log must record the response status")
	assertLogsHideSecrets(t, logs)
}

// TestSecurityErrorEnvelopeHidesInternals asserts a 5xx generated by a broken
// upstream response carries the standard error envelope without developer
// messages, stack locations or the upstream body.
func TestSecurityErrorEnvelopeHidesInternals(t *testing.T) {
	// Not parallel on purpose: t.Setenv is unsafe in parallel tests and the
	// envelope's developer fields are only suppressed in production.
	t.Setenv("APP_ENV", "production")
	harness.Scenario(t,
		"a 5xx generated by a broken upstream response hides internals",
		"status is 500 with success=false and the canonical client message | dev_message, locations, the upstream body, goroutine and stack markers are absent | the failure is still logged server side")

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(constvars.HeaderContentEncoding, "gzip")
		w.Header().Set("Content-Type", "application/fhir+json")
		_, _ = w.Write([]byte(securityUpstreamSecret + " goroutine 1 [running]: runtime/debug.Stack()"))
	}))
	t.Cleanup(upstream.Close)

	core, logs := observer.New(zap.InfoLevel)
	logger := zap.New(core)
	app := harness.NewApp(t)
	app.Middlewares.Log = logger

	req := httptest.NewRequest(http.MethodGet, securityFHIRPath, nil)
	req.Header.Set("Accept-Encoding", "gzip")
	req = req.WithContext(context.WithValue(req.Context(), constvars.CONTEXT_RAW_BODY, []byte{}))
	recorder := httptest.NewRecorder()
	app.Middlewares.Bridge(upstream.URL+"/fhir").ServeHTTP(recorder, req)

	raw := recorder.Body.Bytes()
	require.Equal(t, http.StatusInternalServerError, recorder.Code, "body: %s", raw)

	var envelope map[string]any
	require.NoError(t, json.Unmarshal(raw, &envelope), "error body must be JSON: %s", raw)
	assert.Equal(t, false, envelope["success"], "error envelope must report success=false")
	assert.Equal(t, float64(http.StatusInternalServerError), envelope["status_code"],
		"error envelope must echo the status")
	assert.Equal(t, constvars.ErrClientCannotProcessRequest, envelope["message"],
		"client message must be the canonical one")
	assert.NotContains(t, envelope, "dev_message", "a 5xx must not expose developer messages")
	assert.NotContains(t, envelope, "locations", "a 5xx must not expose stack locations")

	for _, marker := range []string{securityUpstreamSecret, "goroutine", "runtime/debug"} {
		assert.NotContains(t, string(raw), marker, "a 5xx must not echo %q", marker)
	}

	require.NotEmpty(t, logs.All(), "the failure must still be logged server side")
}

// securityApp boots the real harness app and re-mounts its router behind an
// access-logging middleware that writes to a zap observer, and points the
// middleware logger at the same observer.
// Parameters: t is the owning test.
// Returns: the app with the observed router and the captured log entries.
func securityApp(t *testing.T) (*harness.App, *observer.ObservedLogs) {
	t.Helper()
	core, logs := observer.New(zap.InfoLevel)
	logger := zap.New(core)
	app := harness.NewApp(t)
	app.Middlewares.Log = logger

	outer := chi.NewRouter()
	outer.Use(app.Middlewares.RequestIDMiddleware)
	outer.Use(app.Middlewares.Logging(logger))
	outer.Handle("/*", app.Router)
	app.Router = outer
	return app, logs
}

// assertLogsHideSecrets asserts no captured log entry carries any request
// secret or an access-log field that would hold a body or credential.
// Parameters: t is the owning test, logs the captured entries.
// Returns: nothing; fails the test on a leak.
func assertLogsHideSecrets(t *testing.T, logs *observer.ObservedLogs) {
	t.Helper()
	require.NotEmpty(t, logs.All(), "the observer logger must capture at least one entry")

	for _, entry := range logs.All() {
		fields := entry.ContextMap()
		text := entry.Message + " " + fmt.Sprint(fields)
		for _, secret := range []string{
			securityEmail,
			securityIdentifier,
			securityAuthorization,
			securityBody,
		} {
			assert.NotContains(t, text, secret,
				"log entry %q must not expose request secret %q", entry.Message, secret)
		}
		for key := range fields {
			switch strings.ToLower(key) {
			case "body", "request_body", "requestbody", "authorization":
				t.Errorf("log entry %q must not record the field %q", entry.Message, key)
			}
		}
	}
}
