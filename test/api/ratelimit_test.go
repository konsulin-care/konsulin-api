package api

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/middlewares"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/routers"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const (
	// rateLimitHealthPath is the public liveness route used to observe the
	// global ConditionalRateLimit without needing a controller.
	rateLimitHealthPath = "/health"
	// rateLimitNormalMax is the small normal-limiter budget for these tests.
	rateLimitNormalMax = 2
	// rateLimitAPIKeyMax is the small API-key-limiter budget for these tests.
	rateLimitAPIKeyMax = 3
	// rateLimitClientIP is the primary client address under test.
	rateLimitClientIP = "203.0.113.10:41000"
	// rateLimitOtherIP is a distinct client address used to prove per-IP keys.
	rateLimitOtherIP = "203.0.113.11:42000"
	// rateLimitPlainBody is the body httprate writes for a limited request.
	rateLimitPlainBody = "Too Many Requests"
)

// rateLimitResponse is one response from the real router.
type rateLimitResponse struct {
	status int
	header http.Header
	body   []byte
}

// newRateLimitApp builds an isolated app whose global limiter uses the given
// small budgets. The app is rebuilt after mutating the configuration fields
// CreateRateLimiters reads, so each test starts with fresh limiter counters.
// Parameters: t is the owning test, normalMax and apiKeyMax are the per-second
// budgets for normal and API-key traffic.
// Returns: the app with a router built from the requested limits.
func newRateLimitApp(t *testing.T, normalMax, apiKeyMax int) *harness.App {
	t.Helper()
	app := harness.NewApp(t)
	app.Config.App.MaxRequests = normalMax
	app.Config.App.SuperadminAPIKeyRateLimit = apiKeyMax
	router := chi.NewRouter()
	// Controllers may be nil: this test only exercises the global middleware
	// chain through the public /health route.
	routers.SetupRoutes(router, app.Config, zap.NewNop(), app.Middlewares, routers.Controllers{})
	app.Router = router
	return app
}

// doRateLimitRequest sends one request through the real router with an
// explicit client address (the harness request helper cannot set RemoteAddr).
// Parameters: app is the target app, path the request target, remoteAddr the
// client address, apiKey the optional X-API-Key header value.
// Returns: the status, headers and raw body.
func doRateLimitRequest(app *harness.App, path, remoteAddr, apiKey string) rateLimitResponse {
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.RemoteAddr = remoteAddr
	if apiKey != "" {
		request.Header.Set(middlewares.HeaderAPIKey, apiKey)
	}
	recorder := httptest.NewRecorder()
	app.Router.ServeHTTP(recorder, request)
	return rateLimitResponse{
		status: recorder.Code,
		header: recorder.Header(),
		body:   recorder.Body.Bytes(),
	}
}

// TestNormalRateLimiterRejectsAfterConfiguredCount asserts the normal limiter
// allows exactly App.MaxRequests requests per key and then answers 429 with the
// limiter's Too Many Requests body and a Retry-After hint.
func TestNormalRateLimiterRejectsAfterConfiguredCount(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"the normal limiter allows exactly App.MaxRequests requests per key",
		fmt.Sprintf("the first %d requests per client IP return 200 | the next request returns 429 with a Retry-After hint and body %q", rateLimitNormalMax, rateLimitPlainBody))

	app := newRateLimitApp(t, rateLimitNormalMax, rateLimitAPIKeyMax)

	for attempt := 1; attempt <= rateLimitNormalMax; attempt++ {
		response := doRateLimitRequest(app, rateLimitHealthPath, rateLimitClientIP, "")
		require.Equal(t, http.StatusOK, response.status,
			"request %d within the budget must pass, body: %s", attempt, response.body)
	}

	blocked := doRateLimitRequest(app, rateLimitHealthPath, rateLimitClientIP, "")
	require.Equal(t, http.StatusTooManyRequests, blocked.status,
		"the request past App.MaxRequests must be rate limited, body: %s", blocked.body)
	assertRateLimited(t, blocked)
}

// TestAPIKeyRequestsUseOwnLimiterBudget asserts API-key traffic draws from
// App.SuperadminAPIKeyRateLimit rather than the normal budget: it may exceed
// App.MaxRequests, then blocks on its own count without consuming the normal
// per-IP budget.
func TestAPIKeyRequestsUseOwnLimiterBudget(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"API-key traffic draws from App.SuperadminAPIKeyRateLimit rather than the normal budget",
		fmt.Sprintf("exactly %d API-key requests return 200 then the next returns 429 with Retry-After | the normal per-IP budget still blocks after App.MaxRequests", rateLimitAPIKeyMax))

	const normalMax = 1
	app := newRateLimitApp(t, normalMax, rateLimitAPIKeyMax)
	apiKey := app.Config.App.SuperadminAPIKey
	require.NotEmpty(t, apiKey, "harness must configure a superadmin API key")

	for attempt := 1; attempt <= rateLimitAPIKeyMax; attempt++ {
		response := doRateLimitRequest(app, rateLimitHealthPath, rateLimitClientIP, apiKey)
		require.Equal(t, http.StatusOK, response.status,
			"API-key request %d must use its own budget, body: %s", attempt, response.body)
	}

	blocked := doRateLimitRequest(app, rateLimitHealthPath, rateLimitClientIP, apiKey)
	require.Equal(t, http.StatusTooManyRequests, blocked.status,
		"API-key traffic must block at SuperadminAPIKeyRateLimit, body: %s", blocked.body)
	assertRateLimited(t, blocked)

	// API-key traffic must not have spent the normal per-IP budget: the first
	// keyless request from the same IP still passes, the next one blocks at 1.
	normalFirst := doRateLimitRequest(app, rateLimitHealthPath, rateLimitClientIP, "")
	require.Equal(t, http.StatusOK, normalFirst.status,
		"API-key limits must not consume the normal per-IP budget, body: %s", normalFirst.body)
	normalBlocked := doRateLimitRequest(app, rateLimitHealthPath, rateLimitClientIP, "")
	assert.Equal(t, http.StatusTooManyRequests, normalBlocked.status,
		"normal traffic must still enforce App.MaxRequests, body: %s", normalBlocked.body)
}

// TestRateLimitsArePerClientIP asserts the limits are keyed by client IP: one
// exhausted address is blocked while a different address keeps a fresh budget.
func TestRateLimitsArePerClientIP(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"the limits are keyed by client IP",
		"an exhausted client IP is blocked while a different address keeps a fresh budget")

	tests := []struct {
		name   string
		apiKey bool
		limit  int
	}{
		{name: "normal limiter", limit: 1},
		{name: "api key limiter", apiKey: true, limit: 1},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, tt.name,
				fmt.Sprintf("the first %d request from a client IP returns 200 and the next returns 429 | a different client IP keeps a fresh budget", tt.limit))
			app := newRateLimitApp(t, tt.limit, tt.limit)
			apiKey := ""
			if tt.apiKey {
				apiKey = app.Config.App.SuperadminAPIKey
				require.NotEmpty(t, apiKey, "harness must configure a superadmin API key")
			}

			first := doRateLimitRequest(app, rateLimitHealthPath, rateLimitClientIP, apiKey)
			require.Equal(t, http.StatusOK, first.status,
				"first request from a client IP must pass, body: %s", first.body)

			blocked := doRateLimitRequest(app, rateLimitHealthPath, rateLimitClientIP, apiKey)
			require.Equal(t, http.StatusTooManyRequests, blocked.status,
				"the same client IP must be rate limited, body: %s", blocked.body)

			other := doRateLimitRequest(app, rateLimitHealthPath, rateLimitOtherIP, apiKey)
			assert.Equal(t, http.StatusOK, other.status,
				"a different client IP must keep its own budget, body: %s", other.body)
		})
	}
}

// assertRateLimited asserts the response is a real global-limiter rejection:
// status 429, a Retry-After hint and the limiter's standard Too Many Requests
// body. The global httprate middleware answers before ErrorHandler, so it does
// not wrap this in the JSON envelope the controller-level limiters use.
// Parameters: t is the owning test, response is the observed response.
func assertRateLimited(t *testing.T, response rateLimitResponse) {
	t.Helper()
	assert.NotEmpty(t, response.header.Get("Retry-After"),
		"a rate-limited response must carry a Retry-After hint")
	assert.Equal(t, rateLimitPlainBody, string(bytes.TrimSpace(response.body)),
		"the global limiter must answer with the standard Too Many Requests body")
}
