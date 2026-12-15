package api

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/testkit"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gatewayGuardRoute is one route registered behind middlewares.RequireGateway.
type gatewayGuardRoute struct {
	name   string
	method string
	path   string
}

// gatewayGuardState is one fake gateway status exercised against every route.
type gatewayGuardState struct {
	name           string
	status         testkit.GatewayStatus
	wantStatus     int
	wantDevMessage string
	wantMessage    string
}

// gatewayGuardRoutes is the explicit table of every route registered behind
// middlewares.RequireGateway: payments, federation callbacks and deliveries,
// referrals, services and research. Each state of the fake gateway status is
// exercised against every entry.
var gatewayGuardRoutes = []gatewayGuardRoute{
	{"pay service", http.MethodPost, "/api/v1/pay/service"},
	{"pay appointment", http.MethodPost, "/api/v1/pay/appointment"},
	{"federation events", http.MethodPost, "/api/v1/federation/events"},
	{"federation deliveries", http.MethodPost, "/api/v1/federation/deliveries/{listing}"},
	{"federation referrals", http.MethodPost, "/api/v1/federation/referrals"},
	{"referrals send", http.MethodPost, "/api/v1/referrals"},
	{"referrals incoming", http.MethodGet, "/api/v1/referrals/incoming"},
	{"referrals confirm", http.MethodPost, "/api/v1/referrals/incoming/{id}/confirm"},
	{"referrals reject", http.MethodPost, "/api/v1/referrals/incoming/{id}/reject"},
	{"services list", http.MethodGet, "/api/v1/services"},
	{"services invoke", http.MethodPost, "/api/v1/services/{provider}/{name}"},
	{"services sync", http.MethodPost, "/api/v1/services/{provider}/{name}/sync"},
	{"service request", http.MethodGet, "/api/v1/services/requests/{id}"},
	{"research request export", http.MethodPost, "/api/v1/research/requests"},
	{"research list requests", http.MethodGet, "/api/v1/research/requests"},
	{"federation research export", http.MethodPost, "/api/v1/federation/research/exports"},
	{"federation research download", http.MethodGet, "/api/v1/federation/research/exports/downloads/{token}"},
}

// The client messages the RequireGateway guard serves. They identify the
// guard's rejection unambiguously: a controller may answer 503 GATEWAY_NOT_
// CONFIGURED for a missing production seam, but never with these texts.
const (
	guardNotConfiguredMessage = "This endpoint requires the federation gateway. " +
		"Configure APP_GATEWAY_URL and enroll this party to use it."
	guardNotEnrolledMessage = "This endpoint requires the federation gateway. " +
		"Enroll this party to use it."
)

// TestRequireGatewayGuardSweepsEveryRoute asserts the standalone and enrollment
// behaviour of every RequireGateway route: with the gateway disabled each one
// answers 503 GATEWAY_NOT_CONFIGURED, with the gateway enabled but not enrolled
// each one answers 503 GATEWAY_NOT_ENROLLED, and an enrolled gateway lets the
// request through to the controller instead of serving the guard rejection.
func TestRequireGatewayGuardSweepsEveryRoute(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"the standalone and enrollment behaviour of every RequireGateway route",
		"disabled answers 503 GATEWAY_NOT_CONFIGURED | enabled but not enrolled answers 503 GATEWAY_NOT_ENROLLED | an enrolled gateway lets the request reach the controller instead of the guard rejection")

	states := []gatewayGuardState{
		{
			name:           "disabled",
			status:         testkit.DisabledGateway(),
			wantStatus:     http.StatusServiceUnavailable,
			wantDevMessage: "GATEWAY_NOT_CONFIGURED",
			wantMessage:    guardNotConfiguredMessage,
		},
		{
			name:           "enabled but not enrolled",
			status:         testkit.UnenrolledGateway(),
			wantStatus:     http.StatusServiceUnavailable,
			wantDevMessage: "GATEWAY_NOT_ENROLLED",
			wantMessage:    guardNotEnrolledMessage,
		},
		{
			name:   "enrolled",
			status: testkit.EnrolledGateway(),
		},
	}

	for _, state := range states {
		state := state
		t.Run(state.name, func(t *testing.T) {
			t.Parallel()
			runGatewayGuardState(t, state)
		})
	}
}

// runGatewayGuardState exercises every guarded route under one gateway state.
// Parameters: t is the owning state subtest, state is the gateway state.
func runGatewayGuardState(t *testing.T, state gatewayGuardState) {
	t.Helper()
	stateCriteria := "the request passes the guard and reaches the controller"
	if state.wantStatus != 0 {
		stateCriteria = fmt.Sprintf("every route is rejected with status %d, dev_message %q and message %q", state.wantStatus, state.wantDevMessage, state.wantMessage)
	}
	harness.Scenario(t, state.name, stateCriteria)
	app := harness.NewApp(t, harness.WithGateway(state.status))

	for _, route := range gatewayGuardRoutes {
		route := route
		t.Run(route.name, func(t *testing.T) {
			assertGatewayGuardRoute(t, app, state, route)
		})
	}
}

// assertGatewayGuardRoute runs one route under one gateway state and asserts
// the guard either rejects it or lets it reach the controller.
// Parameters: t is the owning route subtest, app is the harness app, state is
// the gateway state, route is the guarded route.
func assertGatewayGuardRoute(t *testing.T, app *harness.App, state gatewayGuardState, route gatewayGuardRoute) {
	t.Helper()
	criteria := fmt.Sprintf("%s %s passes the guard when enrolled", route.method, route.path)
	if state.wantStatus != 0 {
		criteria = fmt.Sprintf("%s %s is rejected with status %d, dev_message %q and message %q", route.method, route.path, state.wantStatus, state.wantDevMessage, state.wantMessage)
	}
	harness.Scenario(t, route.name, criteria)
	status, _, body := app.As().Do(route.method, route.path, nil)

	if state.wantStatus == 0 {
		assertGatewayGuardPassed(t, route, body)
		return
	}
	assertGatewayGuardRejected(t, route, state, status, body)
}

// assertGatewayGuardPassed asserts an enrolled request reaches the controller
// instead of serving a guard rejection.
// Parameters: t is the owning route subtest, route is the guarded route, body
// is the decoded response body.
func assertGatewayGuardPassed(t *testing.T, route gatewayGuardRoute, body any) {
	t.Helper()
	message := responseMessage(body)
	assert.NotEqual(t, guardNotConfiguredMessage, message,
		"%s %s must pass the guard when enrolled, body: %v",
		route.method, route.path, body)
	assert.NotEqual(t, guardNotEnrolledMessage, message,
		"%s %s must pass the guard when enrolled, body: %v",
		route.method, route.path, body)
}

// assertGatewayGuardRejected asserts the guard serves its rejection envelope
// for a disabled or unenrolled gateway.
// Parameters: t is the owning route subtest, route is the guarded route, state
// is the gateway state, status is the response status, body is the decoded body.
func assertGatewayGuardRejected(t *testing.T, route gatewayGuardRoute, state gatewayGuardState, status int, body any) {
	t.Helper()
	envelope := requireEnvelope(t, body)
	assert.Equal(t, state.wantStatus, status,
		"%s %s must be rejected by the guard, body: %v",
		route.method, route.path, body)
	assert.Equal(t, false, envelope["success"],
		"%s %s must answer the error envelope, body: %v",
		route.method, route.path, body)
	assert.Equal(t, state.wantDevMessage, envelope["dev_message"],
		"%s %s must name the gateway state, body: %v",
		route.method, route.path, body)
	assert.Equal(t, state.wantMessage, envelope["message"],
		"%s %s must serve the guard's client message, body: %v",
		route.method, route.path, body)
}

// responseMessage extracts the client-facing message of any response body: the
// envelope's message field or, for handlers that answer plain text (the
// federation callback verifier answers "Unauthorized"), the raw body itself.
// Parameters: body is the decoded response body.
// Returns: the message, or "" when the body carries none.
func responseMessage(body any) string {
	envelope, ok := body.(map[string]any)
	if !ok {
		message, _ := body.(string)
		return message
	}
	message, _ := envelope["message"].(string)
	return message
}

// requireEnvelope decodes a response body that must be the standard error or
// success envelope.
// Parameters: t is the owning test, body the decoded response body.
// Returns: the envelope.
func requireEnvelope(t *testing.T, body any) map[string]any {
	t.Helper()
	envelope, ok := body.(map[string]any)
	require.True(t, ok, "response must decode to a JSON envelope, got: %v", body)
	return envelope
}
