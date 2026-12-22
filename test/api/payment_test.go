package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/konsulin-care/gateway-sdk-go/wire"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/controllers"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/middlewares"
	"github.com/konsulin-care/konsulin-api/internal/app/drivers/gateway"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/payments"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const (
	// paymentSettlementPath is the federation callback the test mounts with the
	// real federation controller and the real verification middleware.
	paymentSettlementPath = "/api/v1/federation/events"
	// paymentSettlementIsolatedEnv marks the child process that runs the
	// scenario: the payment usecase is a process-wide singleton, so the app must
	// be the first one booted in its process.
	paymentSettlementIsolatedEnv = "KONSULIN_TEST_PAYMENT_SETTLEMENT_ISOLATED"
	// paymentParty is the own party id the settlement external IDs embed.
	paymentParty = "pty-payment-settlement"
)

// paymentIDs are the six appointment ids carried by the settlement external ID.
var paymentIDs = []string{"slot-1", "role-1", "patient-1", "invoice-1", "service-1", "appointment-1"}

// TestPaymentSettlementContract asserts the settlement side effects of the
// payment controller and usecase: a signed PAID event updates the Slot with a
// transaction PUT, an EXPIRED event releases the reservation, and a canceled
// (failed) payment creation rolls back the Slot, Invoice and Appointment with
// one transaction bundle. The route sits behind RequireGateway, so a disabled
// gateway answers 503 before the handler runs.
func TestPaymentSettlementContract(t *testing.T) {
	harness.Scenario(t,
		"the settlement side effects of the payment controller and usecase",
		"a signed PAID event updates the Slot via one transaction PUT | EXPIRED releases the reservation | CANCELED rolls back Slot, Invoice and Appointment in one bundle | a disabled gateway answers 503 before the handler without writing to Blaze")
	if os.Getenv(paymentSettlementIsolatedEnv) == "1" {
		runPaymentSettlementScenario(t)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestPaymentSettlementContract$")
	cmd.Env = append(os.Environ(), paymentSettlementIsolatedEnv+"=1")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "isolated payment settlement scenario failed:\n%s", out)
}

// runPaymentSettlementScenario boots the real router fakes in the isolated
// child process, mounts the real federation controller with the settlement
// handler on the real verification middleware, and drives the three events.
func runPaymentSettlementScenario(t *testing.T) {
	env := newSignatureEnv(t)
	env.app.Config.Gateway.PartyID = paymentParty
	server := paymentSettlementServer(t, env)
	paymentSeed(env.app.Blaze)

	tests := []struct {
		name      string
		status    string
		criteria  string
		wantCalls map[string]string
	}{
		{
			name:      "paid settlement updates the slot with a transaction PUT",
			status:    "PAID",
			criteria:  "status is 200 and one transaction PUTs Slot slot-1 with status busy",
			wantCalls: map[string]string{"Slot/" + paymentIDs[0]: http.MethodPut},
		},
		{
			name:      "expired settlement releases the reservation",
			status:    "EXPIRED",
			criteria:  "status is 200 and one transaction DELETEs the reserved Slot slot-1",
			wantCalls: map[string]string{"Slot/" + paymentIDs[0]: http.MethodDelete},
		},
		{
			name:     "failed payment creation rolls back slot, invoice and appointment",
			status:   "CANCELED",
			criteria: "status is 200 and one transaction DELETEs Slot slot-1, Invoice invoice-1 and Appointment appointment-1",
			wantCalls: map[string]string{
				"Slot/" + paymentIDs[0]:        http.MethodDelete,
				"Invoice/" + paymentIDs[3]:     http.MethodDelete,
				"Appointment/" + paymentIDs[5]: http.MethodDelete,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			harness.Scenario(t, tt.name, tt.criteria)
			env.app.Blaze.ResetRequests()
			status, raw := paymentPostSettlement(t, server, env, tt.status)
			require.Equal(t, http.StatusOK, status, "signed settlement must be accepted, body: %s", raw)

			bundle := paymentTransactionBundle(t, env.app)
			for url, method := range tt.wantCalls {
				entry := bundle.entry(t, url)
				assert.Equal(t, method, entry.Request.Method,
					"%s must be written with %s", url, method)
				if tt.status == "PAID" && url == "Slot/"+paymentIDs[0] {
					assert.Equal(t, "busy", entry.Resource["status"],
						"the paid settlement must set the slot busy")
				}
			}
		})
	}

	t.Run("settlement stays behind RequireGateway", func(t *testing.T) {
		harness.Scenario(t,
			"settlement stays behind RequireGateway",
			"status is 503 when the gateway is disabled | no transaction is posted to Blaze")
		env.app.Gateway.EnabledValue = false
		env.app.Blaze.ResetRequests()
		status, raw := paymentPostSettlement(t, server, env, "PAID")
		assert.Equal(t, http.StatusServiceUnavailable, status,
			"a disabled gateway must reject the settlement, body: %s", raw)
		assert.Empty(t, transactionPosts(env.app), "a gated settlement must not write to Blaze")
	})
}

// paymentSettlementServer mounts the real federation controller with the
// settlement handler behind the real RequireGateway and event verification
// middlewares, mirroring the production federation route.
// Parameters: t is the owning test; env is the signed-callback environment.
// Returns: the test server URL holder.
func paymentSettlementServer(t *testing.T, env *signatureEnv) *httptest.Server {
	t.Helper()
	// The harness already booted the process-wide payment usecase; this call
	// returns that same instance, so the handler writes through the app's fake
	// Blaze and uses the app's config pointer.
	usecase := payments.NewPaymentUsecase(payments.PaymentUsecaseDeps{
		InternalConfig: env.app.Config,
		Gateway:        payments.GatewayDeps{},
		Logger:         zap.NewNop(),
	})
	require.NotNil(t, usecase, "the harness must have built the payment usecase")
	sink, ok := usecase.(payments.SettlementEventSink)
	require.True(t, ok, "the payment usecase must implement the settlement sink")

	federation := controllers.NewFederationController(zap.NewNop())
	federation.RegisterEventHandler(controllers.PurposeSettlementNotification, func(r *http.Request) error {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return err
		}
		event, err := payments.DecodeSettlementEvent(body)
		if err != nil {
			return err
		}
		return sink.HandleSettlement(r.Context(), event)
	})

	verify, err := gateway.VerifyMiddleware(wire.TypEvent)
	require.NoError(t, err, "event verification must be constructible")
	router := chi.NewRouter()
	router.With(middlewares.RequireGateway(env.app.Gateway), verify).
		Post(paymentSettlementPath, federation.HandleEvent)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	return server
}

// paymentPostSettlement posts one gateway-signed settlement event.
// Parameters: t is the owning test; server is the mounted settlement route;
// env carries the minter and party id; status is the settlement status.
// Returns: the status code and raw response body.
func paymentPostSettlement(t *testing.T, server *httptest.Server, env *signatureEnv, status string) (int, []byte) {
	t.Helper()
	body := paymentEventBody(t, status)
	webhookID := "wh-payment-" + status
	token := env.mint(t, wire.TypEvent, env.eventClaims(webhookID, body))
	req, err := http.NewRequest(http.MethodPost, server.URL+paymentSettlementPath, bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Webhook-Id", webhookID)
	req.Header.Set("Content-Type", "application/json")
	resp, err := server.Client().Do(req)
	require.NoError(t, err, "settlement request must complete")
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, raw
}

// paymentEventBody marshals one settlement event for the canonical appointment.
// Parameters: t is the owning test; status is the settlement status.
// Returns: the exact request body bytes.
func paymentEventBody(t *testing.T, status string) []byte {
	t.Helper()
	opaque, err := payments.BuildAppointmentOpaque(paymentIDs)
	require.NoError(t, err)
	body, err := json.Marshal(map[string]any{
		"payment_id":  "pay-1",
		"external_id": paymentParty + ":" + string(constvars.AppointmentPaymentService) + ":" + opaque,
		"status":      status,
		"amount":      150000,
		"currency":    "IDR",
	})
	require.NoError(t, err)
	return body
}

// paymentSeed seeds the FHIR resources the PAID settlement reads.
// Parameters: blaze is the app's fake Blaze server.
func paymentSeed(blaze *blazefake.Server) {
	blaze.WithLenient()
	blaze.Seed(map[string]any{
		"resourceType": constvars.ResourceSlot,
		"id":           paymentIDs[0],
		"status":       "busy-tentative",
		"start":        "2026-08-04T09:00:00Z",
		"end":          "2026-08-04T10:00:00Z",
		"schedule":     map[string]any{"reference": "Schedule/schedule-1"},
	})
	blaze.Seed(map[string]any{
		"resourceType":      constvars.ResourcePractitionerRole,
		"id":                paymentIDs[1],
		"active":            true,
		"practitioner":      map[string]any{"reference": "Practitioner/practitioner-1"},
		"healthcareService": []any{map[string]any{"reference": "HealthcareService/" + paymentIDs[4]}},
	})
	blaze.Seed(map[string]any{
		"resourceType": constvars.ResourcePatient,
		"id":           paymentIDs[2],
	})
	blaze.Seed(map[string]any{
		"resourceType": constvars.ResourceInvoice,
		"id":           paymentIDs[3],
		"status":       "issued",
		"totalNet":     map[string]any{"value": 150000, "currency": "IDR"},
	})
	blaze.Seed(map[string]any{
		"resourceType": constvars.ResourceHealthcareService,
		"id":           paymentIDs[4],
	})
	blaze.Seed(map[string]any{
		"resourceType": constvars.ResourceAppointment,
		"id":           paymentIDs[5],
		"status":       constvars.FhirAppointmentStatusPending,
		"start":        "2026-08-04T09:00:00Z",
		"end":          "2026-08-04T10:00:00Z",
		"slot":         []any{map[string]any{"reference": "Slot/" + paymentIDs[0]}},
	})
	blaze.Seed(map[string]any{
		"resourceType": constvars.ResourcePractitioner,
		"id":           "practitioner-1",
		"identifier": []any{map[string]any{
			"system": constvars.FhirSupertokenSystemIdentifier,
			"value":  "practitioner-user",
		}},
	})
	blaze.Seed(map[string]any{
		"resourceType": constvars.ResourceSchedule,
		"id":           "schedule-1",
		"actor":        []any{map[string]any{"reference": "PractitionerRole/" + paymentIDs[1]}},
	})
}

// paymentBundle is the decoded transaction bundle posted to the fake Blaze.
type paymentBundle struct {
	Type  string               `json:"type"`
	Entry []paymentBundleEntry `json:"entry"`
}

// paymentBundleEntry is one entry of the posted transaction bundle.
type paymentBundleEntry struct {
	Request struct {
		Method string `json:"method"`
		URL    string `json:"url"`
	} `json:"request"`
	Resource map[string]any `json:"resource"`
}

// paymentTransactionBundle decodes the single transaction the settlement must
// have posted to the fake Blaze.
// Parameters: t is the owning test; app is the booted harness app.
// Returns: the decoded bundle.
func paymentTransactionBundle(t *testing.T, app *harness.App) paymentBundle {
	t.Helper()
	posts := transactionPosts(app)
	require.Len(t, posts, 1, "the settlement must post exactly one transaction bundle")
	var bundle paymentBundle
	require.NoError(t, json.Unmarshal(posts[0].Body, &bundle), "transaction bundle must be JSON: %s", posts[0].Body)
	require.Equal(t, "transaction", bundle.Type, "the request must post a transaction Bundle")
	return bundle
}

// entry returns the bundle entry targeting url, failing when it is absent.
// Parameters: t is the owning test; url is the FHIR request URL.
// Returns: the matching entry.
func (b paymentBundle) entry(t *testing.T, url string) paymentBundleEntry {
	t.Helper()
	for _, entry := range b.Entry {
		if entry.Request.URL == url {
			return entry
		}
	}
	require.FailNow(t, "transaction bundle has no entry for "+url)
	return paymentBundleEntry{}
}
