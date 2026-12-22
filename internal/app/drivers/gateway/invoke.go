package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"

	"github.com/konsulin-care/gateway-sdk-go/envelope"
	"github.com/konsulin-care/gateway-sdk-go/webhooks"
	"github.com/konsulin-care/gateway-sdk-go/wire"
)

// invokeGuard proves at compile time that the adapter satisfies
// contracts.WebhookInvoker — the interface and the implementation must
// land together so the package compiles at every commit.
var _ contracts.WebhookInvoker = (*Client)(nil)

// webhookInvokeRoutes binds the SDK webhook routes to the adapter's SDK
// client and base URL. A disabled adapter fails closed with
// contracts.ErrGatewayNotConfigured before any I/O.
// Parameters: none — reads the adapter's own state.
// Returns: the SDK webhook routes, or the error explaining why they
// cannot be built. Never panics.
func (c *Client) webhookInvokeRoutes() (*webhooks.Client, error) {
	if !c.enabled {
		return nil, contracts.ErrGatewayNotConfigured
	}
	return webhooks.New(c.sdk, c.baseURL)
}

// invokeRequest builds the SDK invocation request from the sealed compact
// JWE: the payload member is the compact JWE as a JSON string, matching
// the existing webhookBody shape.
// Parameters: to the recipient party, service the listing name, userRef
// the peppered end-user hash, compact the sealed payload.
// Returns: the SDK invocation request, or an error on encoding failure.
// Never panics.
func invokeRequest(to, service, userRef, compact string) (wire.EnqueueWebhookRequest, error) {
	payload, err := json.Marshal(compact)
	if err != nil {
		return wire.EnqueueWebhookRequest{}, fmt.Errorf("gateway: invoke webhook: payload encode: %w", err)
	}
	return wire.EnqueueWebhookRequest{
		To: to, Service: service, UserRef: userRef, Payload: json.RawMessage(payload),
	}, nil
}

// mapInvokeError maps gateway wire error codes onto the contracts invoke
// sentinels while keeping the original *wire.Error in the chain.
// Parameters: err is the error returned by the SDK webhooks.Invoke call.
// Returns: the mapped error, or err unchanged when no sentinel applies.
// Never panics.
func mapInvokeError(err error) error {
	var wireErr *wire.Error
	if !errors.As(err, &wireErr) || wireErr == nil {
		return err
	}
	switch wireErr.Code {
	case "GW-HOOK-010":
		return fmt.Errorf("%w: %w", contracts.ErrListingModeMismatch, err)
	case wire.CodeIdempotencyInProgressGateway, wire.CodeIdempotencyInProgress:
		return fmt.Errorf("%w: %w", contracts.ErrIdempotencyInProgress, err)
	case "GW-HOOK-008":
		return fmt.Errorf("%w: %w", contracts.ErrIdempotencyKeyReused, err)
	}
	return err
}

// Invoke seals one payload and posts it at POST /v1/webhooks through the
// SDK webhook route, party-signed and idempotent, returning the gateway's
// mode-aware result: async carries Mode and WebhookID; sync carries Mode,
// Status, ContentType, Body, WebhookID and QuotaRemaining. A disabled
// adapter reports contracts.ErrGatewayNotConfigured before any I/O.
// Implements contracts.WebhookInvoker.
// Parameters: ctx bounds the call, to the recipient party, service the
// listing name, userRef the peppered end-user hash, data the plaintext
// payload to seal.
// Returns: the mode-aware invoke result, or the error to render through
// MapError. Never panics.
func (c *Client) Invoke(ctx context.Context, to, service, userRef string, data []byte) (*contracts.InvokeResult, error) {
	if !c.enabled {
		return nil, contracts.ErrGatewayNotConfigured
	}
	compact, err := c.sealWebhook(ctx, to, service, data)
	if err != nil {
		return nil, fmt.Errorf("gateway: invoke webhook: %w", err)
	}
	req, err := invokeRequest(to, service, userRef, compact)
	if err != nil {
		return nil, err
	}
	routes, err := c.webhookInvokeRoutes()
	if err != nil {
		return nil, fmt.Errorf("gateway: invoke webhook: %w", err)
	}
	out, err := routes.Invoke(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("gateway: invoke webhook: %w", mapInvokeError(err))
	}
	switch out.Mode {
	case "async":
		return &contracts.InvokeResult{Mode: out.Mode, WebhookID: out.WebhookID}, nil
	case "sync":
		if out.Sync == nil {
			return nil, fmt.Errorf("gateway: invoke webhook: %w", contracts.ErrUnexpectedInvokeMode)
		}
		return &contracts.InvokeResult{
			Mode:           out.Mode,
			WebhookID:      out.WebhookID,
			Status:         out.Sync.StatusCode,
			ContentType:    out.Sync.ContentType,
			Body:           []byte(out.Sync.Body),
			QuotaRemaining: out.QuotaRemaining,
		}, nil
	default:
		return nil, fmt.Errorf("gateway: invoke webhook: %w: %q",
			contracts.ErrUnexpectedInvokeMode, out.Mode)
	}
}

// OpenReply opens one sync reply: a non-2xx provider status reports a
// *contracts.ProviderStatusError naming only the status, a non-jose
// content type fails closed, and an application/jose body is opened with
// envelope.OpenBound under the swapped expectations (from the recipient
// to this party, service unchanged) using APP_PARTY_ENC_PRIVATE_KEY.
// Implements contracts.WebhookInvoker.
// Parameters: ctx bounds the call, to the recipient party, service the
// listing name, res the sync invoke result to open.
// Returns: the opened reply data, or the error explaining the rejection.
// Never panics; plaintext lives in the returned buffer only.
func (c *Client) OpenReply(ctx context.Context, to, service string, res *contracts.InvokeResult) ([]byte, error) {
	if !c.enabled {
		return nil, contracts.ErrGatewayNotConfigured
	}
	if res == nil {
		return nil, errors.New("gateway: open reply: nil invoke result")
	}
	if res.Status < 200 || res.Status > 299 {
		return nil, &contracts.ProviderStatusError{Status: res.Status}
	}
	if !isJOSEContentType(res.ContentType) {
		return nil, fmt.Errorf("gateway: open reply: content type %q is not %s",
			res.ContentType, wire.ContentTypeJOSE)
	}
	ownKey, err := ownEncPrivateKey()
	if err != nil {
		return nil, fmt.Errorf("gateway: open reply: %w", err)
	}
	opened, err := envelope.OpenBound(ctx, string(res.Body), ownKey, envelope.Expectations{
		From: to, To: c.partyID, Service: service,
	}, nil, time.Now)
	if err != nil {
		return nil, fmt.Errorf("gateway: open reply: open bound: %w", err)
	}
	return opened, nil
}
