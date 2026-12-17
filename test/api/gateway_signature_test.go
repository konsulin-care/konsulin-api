package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/konsulin-care/gateway-sdk-go/gatewaytest"
	"github.com/konsulin-care/gateway-sdk-go/wire"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// signatureEventPath is the gateway-signed event callback.
	signatureEventPath = "/api/v1/federation/events"
	// signatureDeliveryPath is the gateway-signed delivery callback for the
	// listing the signed tokens below carry as their service claim.
	signatureDeliveryPath = "/api/v1/federation/deliveries/konsulin-calendar"
	// signatureSelf is the party id the signed tokens are addressed to and
	// the value the harness verifier requires as aud.
	signatureSelf = "pty-signature-self"
	// signatureService is the delivery listing/service the tokens carry.
	signatureService = "konsulin-calendar"
)

// signatureEnv is one app booted against a fake gateway JWKS endpoint and a
// miniredis the federation verifier resolves webhook ids in, plus the key
// that mints gateway-signed tokens the app accepts.
type signatureEnv struct {
	app    *harness.App
	minter *gatewaytest.Minter
	self   string
	cache  *miniredis.Miniredis
}

// newSignatureEnv starts a fake gateway JWKS server and a miniredis, points
// the environment the federation VerifyMiddleware reads (APP_GATEWAY_URL,
// APP_PARTY_ID, REDIS_*) at them, and then boots the real router through the
// harness. The app's published gateway status is the harness default
// (enabled and enrolled), so RequireGateway lets a verified callback through.
// Not parallel on purpose: the environment is process-wide and t.Setenv
// forbids parallel tests.
// Parameters: t is the owning test.
// Returns: the booted app and its token minter.
func newSignatureEnv(t *testing.T) *signatureEnv {
	t.Helper()
	minter, err := gatewaytest.NewMinter()
	require.NoError(t, err)
	jwks, err := minter.JWKS()
	require.NoError(t, err)
	srv, err := gatewaytest.NewJWKSServer(jwks)
	require.NoError(t, err)
	t.Cleanup(srv.Close)

	mr := miniredis.RunT(t)
	host, port, err := net.SplitHostPort(mr.Addr())
	require.NoError(t, err)
	t.Setenv("REDIS_HOST", host)
	t.Setenv("REDIS_PORT", port)
	t.Setenv("REDIS_PASSWORD", "")
	// The verifier fetches APP_GATEWAY_URL/.well-known/jwks; the fake server
	// answers every path with the same document.
	t.Setenv("APP_GATEWAY_URL", srv.URL())
	t.Setenv("APP_PARTY_ID", signatureSelf)

	return &signatureEnv{app: harness.NewApp(t), minter: minter, self: signatureSelf, cache: mr}
}

// claims returns the claim skeleton every gateway-signed callback carries:
// iss gateway, aud this party, a sender sub, a scope, a purpose, a jti and an
// iat/exp pair around the wall clock.
// Parameters: purpose is the kind's purpose claim.
// Returns: the claims map to extend per test.
func (e *signatureEnv) claims(purpose string) map[string]any {
	now := time.Now()
	return map[string]any{
		"iss":     "gateway",
		"aud":     e.self,
		"sub":     "pty-signature-sender",
		"scope":   "listing:" + signatureService,
		"purpose": purpose,
		"jti":     "jti-" + purpose,
		"iat":     now.Add(-time.Minute).Unix(),
		"exp":     now.Add(5 * time.Minute).Unix(),
	}
}

// eventClaims returns a settlement-notification event claims object covering
// body: purpose settlement-notification, a webhook id and its body digest.
// Parameters: webhookID is the invocation id; body is the exact request body.
// Returns: the claims object.
func (e *signatureEnv) eventClaims(webhookID string, body []byte) map[string]any {
	c := e.claims(wire.PurposeSettlementNotification)
	c["webhook_id"] = webhookID
	c["body_sha256"] = bodyDigest(body)
	return c
}

// deliveryClaims returns a webhook-delivery claims object covering body and
// carrying the service/listing claims the delivery callback checks.
// Parameters: webhookID is the invocation id; body is the exact request body.
// Returns: the claims object.
func (e *signatureEnv) deliveryClaims(webhookID string, body []byte) map[string]any {
	c := e.claims(wire.PurposeWebhookDelivery)
	c["webhook_id"] = webhookID
	c["body_sha256"] = bodyDigest(body)
	c["service"] = signatureService
	c["listing_id"] = "lst-signature-001"
	return c
}

// mint signs claims as an EdDSA compact token of typ with the gateway test
// key whose JWKS the app verifies against.
// Parameters: t is the owning test; typ is the token kind; claims is the
// claims object.
// Returns: the compact JWS.
func (e *signatureEnv) mint(t *testing.T, typ string, claims map[string]any) string {
	t.Helper()
	payload, err := json.Marshal(claims)
	require.NoError(t, err)
	tok, err := e.minter.Mint(typ, payload)
	require.NoError(t, err)
	return tok
}

// post sends one callback through the real router with the token as bearer
// credentials and the matching Webhook-Id header.
// Parameters: path is the callback target; tok is the compact JWS; webhookID
// is the transport header value; body is the exact request body.
// Returns: the status code and the raw response body.
func (e *signatureEnv) post(path, tok, webhookID string, body []byte) (int, []byte) {
	request := e.app.As().
		WithHeader("Authorization", "Bearer "+tok).
		WithHeader("Webhook-Id", webhookID)
	status, _, raw := request.DoRaw(http.MethodPost, path, body)
	return status, raw
}

// bodyDigest renders the body_sha256 claim over body: the base64url
// (unpadded) SHA-256 digest the verifier recomputes over the exact bytes.
// Parameters: body is the exact request body bytes.
// Returns: the claim value.
func bodyDigest(body []byte) string {
	sum := sha256.Sum256(body)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// TestGatewaySignedCallbacksAccepted asserts that a correctly signed
// settlement event and a correctly signed webhook delivery pass
// RequireGateway and the federation verifier: the event callback answers 200
// and the delivery callback reaches the controller, which answers 404 for a
// listing with no registered handler (a 401 would mean verification failed).
func TestGatewaySignedCallbacksAccepted(t *testing.T) {
	harness.Scenario(t,
		"a correctly signed settlement event and a correctly signed webhook delivery pass RequireGateway and the federation verifier",
		"the event callback answers 200 | the delivery callback reaches the controller and answers 404 for an unregistered listing")
	env := newSignatureEnv(t)

	eventBody := []byte(`{"event":"settlement.paid","payment_id":"pay-1"}`)
	eventTok := env.mint(t, wire.TypEvent, env.eventClaims("wh-event-ok", eventBody))
	status, raw := env.post(signatureEventPath, eventTok, "wh-event-ok", eventBody)
	assert.Equal(t, http.StatusOK, status,
		"a correctly signed settlement event must be accepted, body: %s", raw)

	deliveryBody := []byte(`{"service":"konsulin-calendar","slot":"s-1"}`)
	deliveryTok := env.mint(t, wire.TypDelivery, env.deliveryClaims("wh-delivery-ok", deliveryBody))
	status, raw = env.post(signatureDeliveryPath, deliveryTok, "wh-delivery-ok", deliveryBody)
	assert.Equal(t, http.StatusNotFound, status,
		"a correctly signed delivery must pass verification and reach the controller, body: %s", raw)
}

// TestGatewaySignedCallbacksRejected asserts that a callback with a bad
// signature (signed by a key outside the gateway JWKS), a wrong audience, or
// an altered body (the digest no longer covers the bytes) is rejected 401 by
// the federation verifier, for both the event and the delivery callback.
func TestGatewaySignedCallbacksRejected(t *testing.T) {
	harness.Scenario(t,
		"a callback with a bad signature, a wrong audience or an altered body is rejected by the federation verifier",
		"both the event and the delivery callback answer 401 for every rejection case")
	env := newSignatureEnv(t)
	body := []byte(`{"event":"settlement.paid"}`)

	foreign, err := gatewaytest.NewMinter()
	require.NoError(t, err)
	badSignature, err := foreign.Mint(wire.TypEvent,
		mustJSON(t, env.eventClaims("wh-bad-sig", body)))
	require.NoError(t, err)

	wrongAudienceClaims := env.eventClaims("wh-bad-aud", body)
	wrongAudienceClaims["aud"] = "pty-someone-else"
	wrongAudience := env.mint(t, wire.TypEvent, wrongAudienceClaims)

	alteredTok := env.mint(t, wire.TypEvent, env.eventClaims("wh-altered", body))

	deliveryBody := []byte(`{"service":"konsulin-calendar"}`)
	deliveryWrongAud := env.deliveryClaims("wh-delivery-aud", deliveryBody)
	deliveryWrongAud["aud"] = "pty-someone-else"

	tests := []struct {
		name      string
		path      string
		token     string
		webhookID string
		body      []byte
	}{
		{
			name:      "event bad signature",
			path:      signatureEventPath,
			token:     badSignature,
			webhookID: "wh-bad-sig",
			body:      body,
		},
		{
			name:      "event wrong audience",
			path:      signatureEventPath,
			token:     wrongAudience,
			webhookID: "wh-bad-aud",
			body:      body,
		},
		{
			name:      "event altered body",
			path:      signatureEventPath,
			token:     alteredTok,
			webhookID: "wh-altered",
			body:      []byte(`{"event":"settlement.paid","tampered":true}`),
		},
		{
			name:      "delivery wrong audience",
			path:      signatureDeliveryPath,
			token:     env.mint(t, wire.TypDelivery, deliveryWrongAud),
			webhookID: "wh-delivery-aud",
			body:      deliveryBody,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			harness.Scenario(t, tt.name, fmt.Sprintf("%s is rejected with status 401", tt.name))
			status, raw := env.post(tt.path, tt.token, tt.webhookID, tt.body)
			assert.Equal(t, http.StatusUnauthorized, status,
				"%s must be rejected by the verifier, body: %s", tt.name, raw)
		})
	}
}

// TestGatewaySignedDeliveryReplayDeduplicated asserts that a replayed gateway
// callback id is rejected as a duplicate: the first delivery reaches the
// controller (404 for an unregistered listing), while the replay of the same
// jti/webhook id is acknowledged 200 with an empty body and never dispatched
// again. The reservation lives in the T06 Redis replay cache the verifier
// consults.
func TestGatewaySignedDeliveryReplayDeduplicated(t *testing.T) {
	harness.Scenario(t,
		"a replayed gateway callback id is rejected as a duplicate",
		"the first delivery reaches the controller with 404 and reserves gw:replay:webhook_id:wh-replay-1 | the replay is acknowledged 200 with an empty body and is never dispatched again")
	env := newSignatureEnv(t)
	body := []byte(`{"service":"konsulin-calendar"}`)
	tok := env.mint(t, wire.TypDelivery, env.deliveryClaims("wh-replay-1", body))

	status, raw := env.post(signatureDeliveryPath, tok, "wh-replay-1", body)
	require.Equal(t, http.StatusNotFound, status,
		"the first delivery must reach the controller, body: %s", raw)
	require.True(t, env.cache.Exists("gw:replay:webhook_id:wh-replay-1"),
		"the delivery id must be reserved in the replay cache")

	status, raw = env.post(signatureDeliveryPath, tok, "wh-replay-1", body)
	assert.Equal(t, http.StatusOK, status,
		"a replayed delivery id must be acknowledged, body: %s", raw)
	assert.Empty(t, raw, "the replay acknowledgement must carry an empty body")
}

// mustJSON marshals claims and fails the test on error.
// Parameters: t is the owning test; claims is the value to marshal.
// Returns: the JSON bytes.
func mustJSON(t *testing.T, claims map[string]any) []byte {
	t.Helper()
	payload, err := json.Marshal(claims)
	require.NoError(t, err)
	return payload
}
