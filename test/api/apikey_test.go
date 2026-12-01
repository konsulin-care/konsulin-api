package api

import (
	"net/http"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/middlewares"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// apiKeyMagicLinkPath is the auth route gated by RequireSuperadminAPIKey.
	apiKeyMagicLinkPath = "/api/v1/auth/magiclink"
	// apiKeySuperadminFHIRPath is a FHIR write only Superadmin may perform.
	apiKeySuperadminFHIRPath = "/fhir/Organization"
	// apiKeyMagicLinkBody is a valid magic-link request payload.
	apiKeyMagicLinkBody = `{"email":"apikey-scenario@example.com"}`
	// apiKeyOrganizationBody is a valid Organization resource payload.
	apiKeyOrganizationBody = `{"resourceType":"Organization","name":"API Key Clinic"}`
)

// TestSuperadminAPIKeyAuthorisesMagicLink asserts a valid X-API-Key authorises
// the key-protected magic-link route and carries the Superadmin role on the
// FHIR proxy. Without the key the same FHIR write is denied, proving the
// request is treated as Superadmin, not as the Guest fallback.
func TestSuperadminAPIKeyAuthorisesMagicLink(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"a valid API key authorises magiclink and acts as Superadmin on the FHIR proxy while a keyless request is denied",
		"valid key returns 200 with a success envelope | API-key FHIR write reaches the fake Blaze | keyless FHIR write returns 401 or 403 | denied FHIR write never reaches the fake Blaze")

	app := harness.NewApp(t)
	key := app.Config.App.SuperadminAPIKey
	require.NotEmpty(t, key, "harness must configure a superadmin API key")

	status, _, body := app.As().WithHeader(middlewares.HeaderAPIKey, key).
		Do(http.MethodPost, apiKeyMagicLinkPath, []byte(apiKeyMagicLinkBody))
	assert.Equal(t, http.StatusOK, status, "valid API key must authorise magiclink, body: %v", body)
	result, ok := body.(map[string]any)
	require.True(t, ok, "magiclink body must decode to an envelope, got: %v", body)
	assert.Equal(t, true, result["success"], "authorised magiclink must return a success envelope")

	app.Blaze.ResetRequests()
	status, _, body = app.As().WithHeader(middlewares.HeaderAPIKey, key).
		Do(http.MethodPost, apiKeySuperadminFHIRPath, []byte(apiKeyOrganizationBody))
	assert.Contains(t, []int{http.StatusOK, http.StatusCreated}, status,
		"API key must act as Superadmin on the FHIR proxy, body: %v", body)
	assert.NotEmpty(t, app.Blaze.Requests(), "API-key FHIR write must reach the fake Blaze")

	app.Blaze.ResetRequests()
	status, _, body = app.As().Do(http.MethodPost, apiKeySuperadminFHIRPath, []byte(apiKeyOrganizationBody))
	assert.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, status,
		"Guest must not reach the Superadmin-only FHIR write, body: %v", body)
	assert.Empty(t, app.Blaze.Requests(), "denied FHIR write must not reach the fake Blaze")
}

// TestAPIKeyRejectionEnvelope asserts a missing or wrong API key on the
// key-protected routes is rejected with a 401/403 error envelope and never
// reaches the handler.
func TestAPIKeyRejectionEnvelope(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"a missing or wrong API key on the key-protected routes is rejected with an error envelope and never reaches the handler",
		"each request returns 401 or 403 | each response is the standard error envelope")

	tests := []struct {
		name   string
		method string
		path   string
		body   []byte
		key    string
	}{
		{name: "magiclink missing key", method: http.MethodPost, path: apiKeyMagicLinkPath, body: []byte(apiKeyMagicLinkBody)},
		{name: "magiclink wrong key", method: http.MethodPost, path: apiKeyMagicLinkPath, body: []byte(apiKeyMagicLinkBody), key: "wrong-api-key"},
		{name: "FHIR proxy wrong key", method: http.MethodPost, path: apiKeySuperadminFHIRPath, body: []byte(apiKeyOrganizationBody), key: "wrong-api-key"},
		{name: "health wrong key", method: http.MethodGet, path: "/health", key: "wrong-api-key"},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, tt.name, "status is 401 or 403 | response is an error envelope")
			app := harness.NewApp(t)
			request := app.As()
			if tt.key != "" {
				request = request.WithHeader(middlewares.HeaderAPIKey, tt.key)
			}
			status, _, body := request.Do(tt.method, tt.path, tt.body)
			assert.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, status,
				"%s %s must be rejected, body: %v", tt.method, tt.path, body)
			assertErrorEnvelope(t, status, body)
		})
	}
}

// TestAPIKeyFailureLimiter asserts repeated wrong API keys from one client IP
// trip the failure limiter: ten attempts return 401 and the eleventh returns
// 429 with a Retry-After hint.
func TestAPIKeyFailureLimiter(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"repeated wrong API keys from one client IP trip the failure limiter",
		"ten attempts return 401 with an error envelope | the eleventh attempt returns 429 with Retry-After 60")

	const maxFailures = 10
	app := harness.NewApp(t)

	for attempt := 1; attempt <= maxFailures; attempt++ {
		status, _, body := app.As().WithHeader(middlewares.HeaderAPIKey, "wrong-api-key").
			Do(http.MethodPost, apiKeyMagicLinkPath, []byte(apiKeyMagicLinkBody))
		assert.Equal(t, http.StatusUnauthorized, status,
			"failed attempt %d must be rejected as unauthorized, body: %v", attempt, body)
		assertErrorEnvelope(t, status, body)
	}

	status, header, _ := app.As().WithHeader(middlewares.HeaderAPIKey, "wrong-api-key").
		Do(http.MethodPost, apiKeyMagicLinkPath, []byte(apiKeyMagicLinkBody))
	assert.Equal(t, http.StatusTooManyRequests, status, "blocked client must be rate limited")
	assert.Equal(t, "60", header.Get("Retry-After"), "blocked client must receive a Retry-After hint")
}

// assertErrorEnvelope asserts body is the standard error envelope for status.
// Parameters: t is the owning test, status the response status, body the
// decoded response body.
func assertErrorEnvelope(t *testing.T, status int, body any) {
	t.Helper()
	envelope, ok := body.(map[string]any)
	require.True(t, ok, "error response must decode to an envelope, got: %v", body)
	assert.Equal(t, false, envelope["success"], "error envelope must report success=false")
	assert.Equal(t, float64(status), envelope["status_code"], "error envelope must echo the status code")
	message, _ := envelope["message"].(string)
	assert.NotEmpty(t, message, "error envelope must carry a client message")
}
