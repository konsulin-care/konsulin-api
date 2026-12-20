package gateway

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"

	"github.com/konsulin-care/gateway-sdk-go/envelope"
	"github.com/konsulin-care/gateway-sdk-go/gatewaytest"
	"github.com/konsulin-care/gateway-sdk-go/wire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestInvokeAsyncPostsSealedPayload covers T1 assertion 1: Invoke posts
// the sealed bound payload to POST /v1/webhooks and returns Mode "async"
// with the gateway's webhook_id on a 202 answer.
// Parameters: t is the test harness.
// Returns: nothing; fails on any deviation.
func TestInvokeAsyncPostsSealedPayload(t *testing.T) {
	gw := gatewaytest.NewGateway()
	t.Cleanup(gw.Close)
	recipient, jwks := newRecipientJWKS(t)
	scriptRecipientJWKS(t, gw, jwks)

	const webhookID = "01JAV3Q6R7K9X2M4N8P0Q1S5T7"
	gw.Script(http.MethodPost, "/v1/webhooks", gatewaytest.ScriptStep{
		Status: http.StatusAccepted,
		Body:   mustJSON(t, wire.EnqueueWebhookResponse{WebhookID: webhookID}),
	})

	c := newWebhookTestAdapter(t, gw.URL())
	data := []byte(`{"link":"https://app.example/ml?token=abc"}`)
	res, err := c.Invoke(context.Background(),
		webhookProviderParty, webhookService, webhookUserRef, data)
	require.NoError(t, err, "the fake gateway's 202 must be accepted")
	require.NotNil(t, res)
	assert.Equal(t, "async", res.Mode, "a 202 answer is async")
	assert.Equal(t, webhookID, res.WebhookID, "must carry the gateway webhook_id")

	rec, ok := webhookRequest(gw.Recorded(), "/v1/webhooks")
	require.True(t, ok, "Invoke must POST /v1/webhooks")
	require.NotEmpty(t, rec.IdempotencyKey,
		"a logical create must carry an Idempotency-Key")

	to, service, userRef, payload := decodeWebhookBody(t, rec.Body)
	assert.Equal(t, webhookProviderParty, to, "must send to")
	assert.Equal(t, webhookService, service, "must send service")
	assert.Equal(t, webhookUserRef, userRef, "must send user_ref")
	require.NotEmpty(t, payload, "must send a payload string")

	opened, err := envelope.OpenBound(context.Background(), payload, recipient,
		envelope.Expectations{
			From: webhookTestParty, To: webhookProviderParty, Service: webhookService,
		}, nil, time.Now)
	require.NoError(t, err, "the recipient must open the payload with OpenBound")
	assert.Equal(t, data, opened, "opened data must equal the original data")
}

// TestInvokeSyncMapsEnvelope covers T1 assertion 2: Invoke returns Mode
// "sync" with the provider status code, content type, raw body,
// webhook_id and relayed quota header on a 200 answer.
// Parameters: t is the test harness.
// Returns: nothing; fails on any deviation.
func TestInvokeSyncMapsEnvelope(t *testing.T) {
	gw := gatewaytest.NewGateway()
	t.Cleanup(gw.Close)
	_, jwks := newRecipientJWKS(t)
	scriptRecipientJWKS(t, gw, jwks)

	const webhookID = "01JAV3Q6R7K9X2M4N8P0Q1S5T8"
	gw.Script(http.MethodPost, "/v1/webhooks", gatewaytest.ScriptStep{
		Status:  http.StatusOK,
		Headers: map[string]string{"X-Quota-Remaining": "17"},
		Body: mustJSON(t, wire.SyncWebhookResponse{
			StatusCode:  201,
			Body:        `{"status":"healthy"}`,
			ContentType: "application/json",
			WebhookID:   webhookID,
		}),
	})

	c := newWebhookTestAdapter(t, gw.URL())
	res, err := c.Invoke(context.Background(),
		webhookProviderParty, webhookService, webhookUserRef, []byte(`{"op":"invoke"}`))
	require.NoError(t, err, "the fake gateway's 200 sync envelope must decode")
	require.NotNil(t, res)
	assert.Equal(t, "sync", res.Mode, "a 200 answer is sync")
	assert.Equal(t, 201, res.Status, "must carry the provider status")
	assert.Equal(t, "application/json", res.ContentType, "must carry the provider content type")
	assert.Equal(t, []byte(`{"status":"healthy"}`), res.Body, "must carry the raw provider body")
	assert.Equal(t, webhookID, res.WebhookID, "must carry the gateway webhook_id")
	require.NotNil(t, res.QuotaRemaining, "must carry the relayed quota header")
	assert.Equal(t, "17", *res.QuotaRemaining, "must relay X-Quota-Remaining verbatim")
}

// TestOpenReplyOpensBoundOrFailsClosed covers T1 assertion 3: OpenReply
// opens a 2xx application/jose reply bound from the recipient to this
// party, returns a *ProviderStatusError for a non-2xx provider status
// (never naming the body), and rejects a non-jose content type.
// Parameters: t is the test harness.
// Returns: nothing; fails on any deviation.
func TestOpenReplyOpensBoundOrFailsClosed(t *testing.T) {
	own, err := ecdh.X25519().GenerateKey(rand.Reader)
	require.NoError(t, err)
	t.Setenv("APP_PARTY_ENC_PRIVATE_KEY",
		base64.StdEncoding.EncodeToString(own.Bytes()))

	c := newWebhookTestAdapter(t, "http://127.0.0.1:1")

	reply := []byte(`{"status":"ok","token":"xyz"}`)
	sealed, err := envelope.SealBound(reply, "provider-enc-kid", own.PublicKey(),
		envelope.Binding{
			From: webhookProviderParty, To: webhookTestParty, Service: webhookService,
		})
	require.NoError(t, err)

	t.Run("opens bound 2xx jose reply", func(t *testing.T) {
		got, err := c.OpenReply(context.Background(),
			webhookProviderParty, webhookService, &contracts.InvokeResult{
				Mode: "sync", Status: http.StatusOK,
				ContentType: wire.ContentTypeJOSE, Body: []byte(sealed),
			})
		require.NoError(t, err, "the bound reply must open")
		assert.Equal(t, reply, got, "must return the opened reply data")
	})

	t.Run("non-2xx provider status", func(t *testing.T) {
		secretBody := []byte(`{"error":"provider-secret-body"}`)
		_, err := c.OpenReply(context.Background(),
			webhookProviderParty, webhookService, &contracts.InvokeResult{
				Mode: "sync", Status: http.StatusUnprocessableEntity,
				ContentType: "application/jose", Body: secretBody,
			})
		require.Error(t, err)
		var statusErr *contracts.ProviderStatusError
		require.True(t, errors.As(err, &statusErr),
			"a non-2xx provider status must surface *ProviderStatusError")
		assert.Equal(t, http.StatusUnprocessableEntity, statusErr.Status)
		assert.Contains(t, statusErr.Error(), "422",
			"the error must name the provider status")
		assert.NotContains(t, statusErr.Error(), string(secretBody),
			"the error must never include the provider body")
	})

	t.Run("non-jose content type", func(t *testing.T) {
		_, err := c.OpenReply(context.Background(),
			webhookProviderParty, webhookService, &contracts.InvokeResult{
				Mode: "sync", Status: http.StatusOK,
				ContentType: "application/json", Body: []byte(`{}`),
			})
		require.Error(t, err, "a non-jose content type must fail closed")
		assert.True(t, strings.Contains(err.Error(), "content type"),
			"the error should explain the content type rejection")
	})
}

// TestInvokeMapsGatewayErrorSentinels covers T2 assertion 1: gateway
// answers GW-HOOK-010, GW-API-002 and GW-HOOK-008 wrap the matching
// contracts sentinels while keeping the *wire.Error in the chain.
// Parameters: t is the test harness.
// Returns: nothing; fails on any deviation.
func TestInvokeMapsGatewayErrorSentinels(t *testing.T) {
	cases := []struct {
		name     string
		code     string
		status   int
		sentinel error
	}{
		{
			name: "listing mode mismatch", code: "GW-HOOK-010",
			status: http.StatusConflict, sentinel: contracts.ErrListingModeMismatch,
		},
		{
			name: "idempotency in progress", code: "GW-API-002",
			status: http.StatusConflict, sentinel: contracts.ErrIdempotencyInProgress,
		},
		{
			name: "idempotency key reused", code: "GW-HOOK-008",
			status: http.StatusUnprocessableEntity, sentinel: contracts.ErrIdempotencyKeyReused,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gw := gatewaytest.NewGateway()
			t.Cleanup(gw.Close)
			_, jwks := newRecipientJWKS(t)
			scriptRecipientJWKS(t, gw, jwks)
			gw.Script(http.MethodPost, "/v1/webhooks", gatewaytest.ScriptStep{
				Status: tc.status,
				Body: mustJSON(t, map[string]any{"error": map[string]string{
					"code": tc.code, "message": "rejected", "request_id": "gw-req-1",
				}}),
			})

			c := newWebhookTestAdapter(t, gw.URL())
			_, err := c.Invoke(context.Background(),
				webhookProviderParty, webhookService, webhookUserRef, []byte(`{}`))
			require.Error(t, err, "a gateway error must surface")
			assert.ErrorIs(t, err, tc.sentinel,
				"the gateway code must wrap its contracts sentinel")
			var wireErr *wire.Error
			require.ErrorAs(t, err, &wireErr,
				"the original *wire.Error must stay in the chain")
			assert.Equal(t, tc.code, wireErr.Code)
		})
	}
}
