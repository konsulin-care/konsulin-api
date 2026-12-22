package harness_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
	"github.com/konsulin-care/konsulin-api/internal/testkit"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gatewayRoute is one RequireGateway route exercised by the wiring test.
type gatewayRoute struct {
	method   string
	path     string
	identity string
	body     []byte
}

// requireGatewayRoutes lists every route the gateway wiring must register
// behind RequireGateway.
var requireGatewayRoutes = []gatewayRoute{
	{method: http.MethodPost, path: "/api/v1/pay/service", identity: constvars.KonsulinRolePatient, body: []byte(`{}`)},
	{method: http.MethodPost, path: "/api/v1/pay/appointment", identity: constvars.KonsulinRolePatient, body: []byte(`{}`)},
	{method: http.MethodPost, path: "/api/v1/federation/events", identity: constvars.KonsulinRoleGuest, body: []byte(`{}`)},
	{method: http.MethodPost, path: "/api/v1/federation/deliveries/interpret", identity: constvars.KonsulinRoleGuest, body: []byte(`{}`)},
	{method: http.MethodPost, path: "/api/v1/federation/referrals", identity: constvars.KonsulinRolePatient, body: []byte(`{}`)},
	{method: http.MethodPost, path: "/api/v1/referrals", identity: constvars.KonsulinRolePatient, body: []byte(`{}`)},
	{method: http.MethodGet, path: "/api/v1/referrals/incoming", identity: constvars.KonsulinRolePatient},
	{method: http.MethodGet, path: "/api/v1/services", identity: constvars.KonsulinRolePatient},
	{method: http.MethodPost, path: "/api/v1/research/requests", identity: constvars.KonsulinRolePatient, body: []byte(`{}`)},
	{method: http.MethodGet, path: "/api/v1/research/requests", identity: constvars.KonsulinRolePatient},
	{method: http.MethodPost, path: "/api/v1/federation/research/exports", identity: constvars.KonsulinRoleGuest, body: []byte(`{}`)},
}

// TestWiredGateway asserts that NewApp registers the real payment,
// federation, services, referral and research controllers: with an enrolled
// gateway the routes resolve to their handlers (and a service sync reaches
// the fake webhook client), while switching the published gateway status to
// disabled or not enrolled makes RequireGateway reject every route with the
// matching dev_message.
// Not parallel on purpose: the production payment, invoice and
// ServiceRequest clients are process-wide singletons whose first
// construction wins, so this test must not race sibling harness tests.
func TestWiredGateway(t *testing.T) {
	// BuildErrorResponse only exposes dev_message outside production.
	t.Setenv("APP_ENV", "development")

	app := harness.NewApp(t)
	require.True(t, app.Gateway.Enabled(), "the harness default must enable the gateway")
	require.True(t, app.Gateway.Enrolled(), "the harness default must enroll the party")

	// Enrolled: every gateway route resolves to a real controller rather than
	// chi's 404. A handler may still fail closed on a missing seam, but the
	// route itself is mounted.
	for _, route := range requireGatewayRoutes {
		status, _, _ := app.As(route.identity).Do(route.method, route.path, route.body)
		assert.NotEqual(t, http.StatusNotFound, status,
			"%s %s must be mounted for an enrolled gateway", route.method, route.path)
	}

	// The real services controller dispatches an inline invocation through
	// the fake gateway webhook client.
	app.Webhooks.Reset()
	app.Webhooks.SetSyncResult([]byte(`{}`), nil)
	status, _, body := app.As(constvars.KonsulinRolePatient).
		Do(http.MethodPost, "/api/v1/services/automation/interpret/sync", []byte(`{}`))
	require.Equal(t, http.StatusOK, status, "body: %v", body)
	calls := app.Webhooks.CallsOfKind(testkit.WebhookSync)
	require.Len(t, calls, 1, "the inline invocation must reach the fake gateway")
	assert.Equal(t, "interpret", calls[0].Service)

	// Enabled but not enrolled: RequireGateway rejects with GATEWAY_NOT_ENROLLED.
	app.Gateway.EnrolledValue = false
	for _, route := range requireGatewayRoutes {
		status, _, body := app.As(route.identity).Do(route.method, route.path, route.body)
		require.Equal(t, http.StatusServiceUnavailable, status,
			"%s %s must answer 503 for a not-enrolled party", route.method, route.path)
		assert.Equal(t, "GATEWAY_NOT_ENROLLED", devMessage(t, body),
			"%s %s dev_message", route.method, route.path)
	}

	// Switching the gateway to disabled: every RequireGateway route answers
	// 503 GATEWAY_NOT_CONFIGURED before any handler runs.
	app.Gateway.EnabledValue = false
	app.Webhooks.SetEnabled(false)
	app.Webhooks.Reset()
	for _, route := range requireGatewayRoutes {
		status, _, body := app.As(route.identity).Do(route.method, route.path, route.body)
		require.Equal(t, http.StatusServiceUnavailable, status,
			"%s %s must answer 503 for a disabled gateway", route.method, route.path)
		assert.Equal(t, "GATEWAY_NOT_CONFIGURED", devMessage(t, body),
			"%s %s dev_message", route.method, route.path)
	}
	assert.Empty(t, app.Webhooks.Calls(), "no gateway call may run while disabled")
}

// devMessage decodes the dev_message of an error envelope.
// Parameters: t is the owning test, body the decoded JSON body.
// Returns: the dev_message, or "" when the body is not an error envelope.
func devMessage(t *testing.T, body any) string {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	var envelope exceptions.CustomError
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return ""
	}
	return envelope.DevMessage
}
