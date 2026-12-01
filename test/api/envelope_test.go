package api

import (
	"bytes"
	"fmt"
	"net/http"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/middlewares"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// envelopeHealthPath is the liveness probe served without authentication.
	envelopeHealthPath = "/health"
	// envelopeMagicLinkPath is the key-protected auth route used to exercise
	// the standard error envelope.
	envelopeMagicLinkPath = "/api/v1/auth/magiclink"
	// envelopeFrontendOrigin is the configured APP_FRONTEND_DOMAIN origin.
	envelopeFrontendOrigin = "http://localhost:3000"
	// envelopeForeignOrigin is an origin the CORS policy must not allow.
	envelopeForeignOrigin = "https://evil.example"
	// envelopeOversizedBodyBytes is a body well beyond any handler limit.
	envelopeOversizedBodyBytes = 2 << 20
)

// TestRequestIDHeaderAndErrorEnvelope asserts the request id middleware
// generates an id when the client sends none, echoes a client-supplied id, and
// that rejected requests still carry the id plus the standard error envelope.
func TestRequestIDHeaderAndErrorEnvelope(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"the request id middleware generates an id when the client sends none, echoes a client-supplied id, and rejected requests still carry the id plus the standard error envelope",
		"health returns 200 with a non-empty request id | a supplied request id is echoed and a missing one is generated | keyless magiclink returns 401 with the request id header and an error envelope")

	tests := []struct {
		name       string
		requestID  string
		wantEchoed bool
	}{
		{name: "generated when absent"},
		{name: "echoed when supplied", requestID: "client-supplied-request-id", wantEchoed: true},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, tt.name, fmt.Sprintf("health returns 200 | request id echoed is %t | keyless magiclink returns 401 with an error envelope", tt.wantEchoed))
			app := harness.NewApp(t)
			request := app.As()
			if tt.requestID != "" {
				request = request.WithHeader(constvars.HeaderXRequestID, tt.requestID)
			}
			status, header, body := request.Do(http.MethodGet, envelopeHealthPath, nil)
			require.Equal(t, http.StatusOK, status, "health must stay public, body: %v", body)
			requestID := header.Get(constvars.HeaderXRequestID)
			assert.NotEmpty(t, requestID, "responses must carry a request id header")
			if tt.wantEchoed {
				assert.Equal(t, tt.requestID, requestID, "client request id must be echoed")
			} else {
				assert.NotEqual(t, tt.requestID, requestID, "generated request id must not be empty")
			}

			status, header, body = app.As().Do(http.MethodPost, envelopeMagicLinkPath, nil)
			require.Equal(t, http.StatusUnauthorized, status, "keyless magiclink must be rejected, body: %v", body)
			assert.NotEmpty(t, header.Get(constvars.HeaderXRequestID),
				"error responses must carry the request id header")
			assertEnvelopeError(t, status, body)
		})
	}
}

// TestCORSUnsupportedOrigin asserts the CORS preflight for the configured
// frontend origin succeeds with the allow-origin and credentials headers, while
// a foreign origin is rejected and receives no allow-origin header.
func TestCORSUnsupportedOrigin(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"the CORS preflight for the configured frontend origin succeeds while a foreign origin is rejected without an allow-origin header",
		"the allowed preflight returns 200 with the frontend origin and credentials allowed | the foreign origin receives no allow-origin header")

	app := harness.NewApp(t)

	allowed := app.As().WithHeader("Origin", envelopeFrontendOrigin).
		WithHeader("Access-Control-Request-Method", http.MethodGet)
	status, header, _ := allowed.Do(http.MethodOptions, envelopeHealthPath, nil)
	assert.Equal(t, http.StatusOK, status, "allowed preflight must succeed")
	assert.Equal(t, envelopeFrontendOrigin, header.Get("Access-Control-Allow-Origin"),
		"allowed preflight must echo the frontend origin")
	assert.Equal(t, "true", header.Get("Access-Control-Allow-Credentials"),
		"allowed preflight must allow credentials")

	foreign := app.As().WithHeader("Origin", envelopeForeignOrigin).
		WithHeader("Access-Control-Request-Method", http.MethodGet)
	_, header, _ = foreign.Do(http.MethodOptions, envelopeHealthPath, nil)
	assert.Empty(t, header.Get("Access-Control-Allow-Origin"),
		"foreign origin must not receive an allow-origin header")
}

// TestHealthAndOversizedBody asserts GET /health returns build info without
// authentication and that a request body far beyond the handler limit is
// rejected with the standard error envelope instead of being processed.
func TestHealthAndOversizedBody(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"GET /health returns build info without authentication and an oversized body is rejected with the standard error envelope",
		"health returns 200 with status OK and version, tag and hash | the oversized request returns 400 with an error envelope")

	app := harness.NewApp(t)

	status, header, body := app.As().Do(http.MethodGet, envelopeHealthPath, nil)
	require.Equal(t, http.StatusOK, status, "health must not require auth, body: %v", body)
	assert.Contains(t, header.Get("Content-Type"), "application/json")
	info, ok := body.(map[string]any)
	require.True(t, ok, "health body must decode to a JSON object, got: %v", body)
	assert.Equal(t, "OK", info["status"])
	for _, key := range []string{"version", "tag", "hash"} {
		_, present := info[key]
		assert.True(t, present, "health must expose build info field %q", key)
	}

	oversized := bytes.Repeat([]byte("x"), envelopeOversizedBodyBytes)
	status, _, body = app.As().WithHeader(middlewares.HeaderAPIKey, app.Config.App.SuperadminAPIKey).
		Do(http.MethodPost, envelopeMagicLinkPath, oversized)
	require.Equal(t, http.StatusBadRequest, status,
		"oversized body must be rejected before processing, body: %v", body)
	assertEnvelopeError(t, status, body)
}

// assertEnvelopeError asserts body is the standard error envelope for status.
// Parameters: t is the owning test, status the response status, body the
// decoded response body.
func assertEnvelopeError(t *testing.T, status int, body any) {
	t.Helper()
	envelope, ok := body.(map[string]any)
	require.True(t, ok, "error response must decode to an envelope, got: %v", body)
	assert.Equal(t, false, envelope["success"], "error envelope must report success=false")
	assert.Equal(t, float64(status), envelope["status_code"],
		"error envelope must echo the response status")
	message, _ := envelope["message"].(string)
	assert.NotEmpty(t, message, "error envelope must carry a client message")
}
