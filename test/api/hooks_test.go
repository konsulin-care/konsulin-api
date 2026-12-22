package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/konsulin-care/gateway-sdk-go/wire"
	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/controllers"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/routers"
	servicecore "github.com/konsulin-care/konsulin-api/internal/app/services/core/services"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const (
	// Paths, the HMAC key the fake gateway verifies with, the Guest uid that
	// owns its async receipt, the seeded stored result and reply, and the
	// sentinel for a fail-closed rejection assertion.
	hooksInterpretPath  = "/api/v1/hook/interpret"
	hooksUnknownPath    = "/api/v1/hook/%s"
	hooksSyncPath       = "/api/v1/hook/synchronous/%s"
	hooksResultPath     = "/api/v1/service-request/%s/result"
	hooksSigningKey     = "hooks-test-signing-key"
	hooksGuestUID       = "guest-user"
	hooksStoredResult   = "result processed"
	hooksSyncReply      = `{"summary":"profile updated"}`
	hooksRejectedStatus = -1
)

// hookCall records one gateway invocation attempt the fake observed.
type hookCall struct {
	Service string
	Valid   bool
}

// hookSignatureClient is a contracts.WebhookInvoker that verifies the inbound
// payload signature the way the gateway does: the client body carries a
// "payload" string and its HMAC-SHA256 "signature"; the invocation envelope
// wraps that body as input. A missing or mismatching signature is refused
// with a gateway 401 wire error before any work, mirroring a rejected signed
// payload. The interpret listing is async; every other listing is sync.
type hookSignatureClient struct {
	mu    sync.Mutex
	key   []byte
	calls []hookCall
	reply []byte
}

// newHookSignatureClient builds the verifying fake gateway client.
// Parameters: key is the HMAC signing key the fake verifies with.
// Returns: the fake.
func newHookSignatureClient(key string) *hookSignatureClient {
	return &hookSignatureClient{key: []byte(key), reply: []byte(hooksSyncReply)}
}

// Invoke verifies the signature, records the invocation and returns an
// async result for interpret and a sync result for every other service.
// Parameters: ctx is ignored, to the recipient party, service the listing
// name, userRef the end-user hash, data the invocation envelope.
// Returns: the mode-aware result and nil, or a 401 wire error for a bad
// signature.
func (c *hookSignatureClient) Invoke(_ context.Context, _, service, _ string, data []byte) (*contracts.InvokeResult, error) {
	if err := c.record(service, data); err != nil {
		return nil, err
	}
	if service == "interpret" {
		return &contracts.InvokeResult{Mode: "async", WebhookID: "wh-hooks-test"}, nil
	}
	return &contracts.InvokeResult{
		Mode: "sync", Status: http.StatusOK,
		ContentType: "application/jose", Body: append([]byte(nil), c.reply...),
	}, nil
}

// OpenReply returns the configured inline reply for a 2xx sync result and a
// ProviderStatusError otherwise.
// Parameters: ctx, to and service are ignored, res the sync invoke result.
// Returns: the opened reply and nil, or the provider status error.
func (c *hookSignatureClient) OpenReply(_ context.Context, _, _ string, res *contracts.InvokeResult) ([]byte, error) {
	if res != nil && (res.Status < 200 || res.Status > 299) {
		return nil, &contracts.ProviderStatusError{Status: res.Status}
	}
	return append([]byte(nil), c.reply...), nil
}

// record verifies the envelope's payload signature and appends the attempt.
// Parameters: service is the listing name, data the invocation envelope.
// Returns: a 401 wire error when the signature does not verify.
func (c *hookSignatureClient) record(service string, data []byte) error {
	valid := c.verify(data)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, hookCall{Service: service, Valid: valid})
	if !valid {
		return &wire.Error{
			Code: "GW-WH-401", Message: "invalid payload signature",
			RequestID: "gw-req-hooks", Status: http.StatusUnauthorized,
		}
	}
	return nil
}

// verify recomputes the HMAC over the envelope's input payload and compares
// it with the carried signature.
// Parameters: data is the invocation envelope the invoker built.
// Returns: whether the signature is present and matches.
func (c *hookSignatureClient) verify(data []byte) bool {
	var envelope struct {
		Input struct {
			Payload   string `json:"payload"`
			Signature string `json:"signature"`
		} `json:"input"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return false
	}
	if envelope.Input.Signature == "" {
		return false
	}
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte(envelope.Input.Payload))
	return hmac.Equal([]byte(envelope.Input.Signature), []byte(hex.EncodeToString(mac.Sum(nil))))
}

// callsOf returns every recorded attempt for one service in call order.
// Parameters: service is the listing name.
// Returns: the matching attempts.
func (c *hookSignatureClient) callsOf(service string) []hookCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []hookCall
	for _, call := range c.calls {
		if call.Service == service {
			out = append(out, call)
		}
	}
	return out
}

// Reset forgets every recorded attempt.
func (c *hookSignatureClient) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = nil
}

// hooksSignedBody builds the client body carrying payload and its HMAC
// signature under key.
// Parameters: t is the owning test, payload the signed string, key the HMAC
// key to sign with.
// Returns: the JSON body bytes.
func hooksSignedBody(t *testing.T, payload, key string) []byte {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(payload))
	body, err := json.Marshal(map[string]string{
		"payload":   payload,
		"signature": hex.EncodeToString(mac.Sum(nil)),
	})
	require.NoError(t, err)
	return body
}

// newHooksApp boots the harness and rebuilds the router over a services
// controller wired to the verifying fake gateway, the real Casbin policy and
// an in-memory ServiceRequest store. Not parallel on purpose: the router
// binds the package-level hook alias controller, which parallel tests in
// this package also replace.
// Parameters: t is the owning test.
// Returns: the app, the receipt store and the verifying gateway fake.
func newHooksApp(t *testing.T) (*harness.App, *servicesRequests, *hookSignatureClient) {
	t.Helper()
	app := harness.NewApp(t)
	directory := &servicesDirectory{listings: servicesListings(app)}
	requests := &servicesRequests{byID: map[string]*fhir_dto.GetServiceRequestOutput{}}
	hooks := newHookSignatureClient(hooksSigningKey)
	// The alias routes run through the package-level published controller, so
	// the invoker is built over the verifying gateway fake before publishing.
	invoker := servicecore.NewInvoker(hooks, directory,
		servicecore.NewFHIRServiceRequestRecorder(requests))
	results := servicecore.NewResultUsecase(requests, &app.Config.Gateway, zap.NewNop())
	ctrl := controllers.ServicesControllerDeps{
		Logger:     zap.NewNop(),
		Directory:  directory,
		Resolver:   servicecore.NewProviderResolver(&app.Config.Gateway),
		Invoker:    invoker,
		Results:    results,
		GatewayEnv: app.Config.Gateway,
		Config:     app.Config,
	}.Build()
	router := chi.NewRouter()
	routers.SetupRoutes(router, app.Config, zap.NewNop(), app.Middlewares, routers.Controllers{
		Services: ctrl,
		Gateway:  app.Gateway,
	})
	app.Router = router
	return app, requests, hooks
}

// TestHookAliasesVerifySignedPayloads asserts the /hook aliases accept a
// correctly signed payload and reject a tampered one: the async interpret
// alias answers 202 and enqueues once, the inline
// /hook/synchronous/modify-profile alias (reachable by Guest per policy)
// answers 200 with the opened reply, while an invalid signature is rejected
// (401 on the inline alias, a fail-closed 5xx on the async alias) and never
// reaches the gateway's forward path. The fail-closed wildcard alias answers
// 404 for every unmapped service name.
func TestHookAliasesVerifySignedPayloads(t *testing.T) {
	harness.Scenario(t,
		"the /hook aliases verify signed payloads: the async interpret alias accepts a valid signature, the inline modify-profile alias opens its reply, and a tampered signature is rejected without forwarding",
		"a valid signature is accepted and forwarded exactly once | the inline reply is returned inline | a tampered signature is rejected and never reaches the forward path | the unmapped hook service fails closed with 404 and never reaches the gateway")

	app, _, hooks := newHooksApp(t)
	guest := app.As()

	syncPath := fmt.Sprintf(hooksSyncPath, "modify-profile")
	tests := []struct {
		name, path, service string
		body                []byte
		want, forwarded     int
	}{
		{
			name: "interpret accepts a valid signature", path: hooksInterpretPath,
			service: "interpret", body: hooksSignedBody(t, `{"text":"hello"}`, hooksSigningKey),
			want: http.StatusAccepted, forwarded: 1,
		},
		{
			name: "interpret rejects an invalid signature", path: hooksInterpretPath,
			service: "interpret", body: hooksSignedBody(t, `{"text":"hello"}`, "wrong-key"),
			want: hooksRejectedStatus, forwarded: 0,
		},
		{
			name: "synchronous modify-profile is reachable by guest", path: syncPath,
			service: "modify-profile", body: hooksSignedBody(t, `{"name":"a"}`, hooksSigningKey),
			want: http.StatusOK, forwarded: 1,
		},
		{
			name: "synchronous modify-profile rejects an invalid signature", path: syncPath,
			service: "modify-profile", body: hooksSignedBody(t, `{"name":"a"}`, "wrong-key"),
			want: http.StatusUnauthorized, forwarded: 0,
		},
	}
	for _, tt := range tests {
		criteria := fmt.Sprintf("status is %d | the gateway is reached once and sees a verdict matching the request | forwarded %d time(s)", tt.want, tt.forwarded)
		if tt.want == hooksRejectedStatus {
			criteria = fmt.Sprintf("the request fails closed with a 4xx or 5xx error envelope | the gateway sees an invalid signature | forwarded %d time(s)", tt.forwarded)
		}
		harness.Scenario(t, tt.name, criteria)
		hooks.Reset()
		status, _, body := guest.Do(http.MethodPost, tt.path, tt.body)
		if tt.want == hooksRejectedStatus {
			// The async alias renders a raw gateway error as its 5xx fallback
			// envelope; the point is that the request fails closed, never 202.
			assert.GreaterOrEqual(t, status, http.StatusBadRequest,
				"%s must be rejected, body: %v", tt.name, body)
			assertErrorEnvelope(t, status, body)
		} else {
			assert.Equal(t, tt.want, status, "%s: body: %v", tt.name, body)
		}
		calls := hooks.callsOf(tt.service)
		require.Len(t, calls, 1, "%s must reach the gateway exactly once", tt.name)
		assert.Equal(t, tt.forwarded == 1, calls[0].Valid,
			"%s: the gateway must see a signature verdict matching the request", tt.name)
	}

	t.Run("unmapped hook service fails closed", func(t *testing.T) {
		harness.Scenario(t, "unmapped hook service fails closed",
			"status is 404 with an error envelope | the gateway is never reached")
		hooks.Reset()
		status, _, body := guest.Do(http.MethodPost,
			fmt.Sprintf(hooksUnknownPath, "notification-service"), hooksSignedBody(t, `{}`, hooksSigningKey))
		assert.Equal(t, http.StatusNotFound, status, "an unmapped hook service must fail closed, body: %v", body)
		assertErrorEnvelope(t, status, body)
		assert.Empty(t, hooks.callsOf("notification-service"),
			"an unmapped hook service must not reach the gateway")
	})
}

// TestServiceRequestResultReadback asserts GET /api/v1/service-request/{id}/result
// returns the stored result for a known id owned by the caller and the
// fail-closed 404 for an unknown id.
func TestServiceRequestResultReadback(t *testing.T) {
	harness.Scenario(t,
		"GET /api/v1/service-request/{id}/result returns the stored result for a known id owned by the caller and the fail-closed 404 for an unknown id",
		"a known id returns 200 with its stored status and result | an unknown id returns 404 with an error envelope")

	app, requests, _ := newHooksApp(t)
	guest := app.As()

	requests.byID["sr-known"] = &fhir_dto.GetServiceRequestOutput{
		ResourceType: "ServiceRequest",
		ID:           "sr-known",
		Status:       "completed",
		Intent:       "order",
		Requester:    fhir_dto.Reference{Reference: hooksGuestUID},
		Note:         []fhir_dto.Annotation{{Text: hooksStoredResult}},
	}

	status, _, body := guest.Do(http.MethodGet, fmt.Sprintf(hooksResultPath, "sr-known"), nil)
	require.Equal(t, http.StatusOK, status, "a known id must return its stored result, body: %v", body)
	view := servicesData(t, body)
	assert.Equal(t, "completed", view["status"], "the stored status must be returned")
	assert.Equal(t, hooksStoredResult, view["result"], "the stored result must be returned")

	status, _, body = guest.Do(http.MethodGet, fmt.Sprintf(hooksResultPath, "sr-unknown"), nil)
	assert.Equal(t, http.StatusNotFound, status, "an unknown id must fail closed 404, body: %v", body)
	assertErrorEnvelope(t, status, body)
}
