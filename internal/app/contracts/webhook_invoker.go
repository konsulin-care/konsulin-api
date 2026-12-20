package contracts

import (
	"context"
	"errors"
	"fmt"
)

// ErrListingModeMismatch indicates the gateway rejected an invocation
// because the listing's configured mode does not match the request route
// (gateway code GW-HOOK-010).
var ErrListingModeMismatch = errors.New("gateway: listing mode mismatch")

// ErrIdempotencyInProgress indicates the same Idempotency-Key is still in
// flight on the gateway (gateway code GW-API-002).
var ErrIdempotencyInProgress = errors.New("gateway: idempotency key still in progress")

// ErrIdempotencyKeyReused indicates the same Idempotency-Key was reused
// with a different request body (gateway code GW-HOOK-008).
var ErrIdempotencyKeyReused = errors.New("gateway: idempotency key reused with a different body")

// ErrUnexpectedInvokeMode indicates the gateway answered an invocation
// with a mode the adapter cannot map to async or sync.
var ErrUnexpectedInvokeMode = errors.New("gateway: unexpected invoke mode")

// InvokeResult is the mode-aware outcome of one mode-agnostic webhook
// invocation. Async results carry Mode "async" and a WebhookID; sync
// results carry Mode "sync" plus the relayed provider response fields.
type InvokeResult struct {
	// Mode is "async" for a 202 enqueue answer or "sync" for a 200
	// relayed envelope.
	Mode string
	// WebhookID is the gateway outbox row id.
	WebhookID string
	// Status is the provider HTTP status on the sync branch.
	Status int
	// ContentType is the provider Content-Type on the sync branch.
	ContentType string
	// Body is the raw provider response body on the sync branch.
	Body []byte
	// QuotaRemaining is the verbatim X-Quota-Remaining header relayed on
	// the sync branch; nil when absent or on the async branch.
	QuotaRemaining *string
}

// ProviderStatusError carries a non-2xx provider status from a sync
// reply. Its message names the status only, never the provider body.
type ProviderStatusError struct {
	// Status is the provider HTTP status code.
	Status int
}

// Error names the provider status without including the response body.
// Parameters: none.
// Returns: a human-readable error string naming the status. Never panics.
func (e *ProviderStatusError) Error() string {
	if e == nil {
		return "gateway: provider status unknown"
	}
	return fmt.Sprintf("gateway: provider status %d", e.Status)
}

// WebhookInvoker routes mode-agnostic webhook invocations through the
// gateway adapter: Invoke seals and posts one invocation at POST
// /v1/webhooks and returns the gateway's mode-aware result; OpenReply
// opens a sync reply according to the result outcome.
type WebhookInvoker interface {
	// Invoke seals one payload and posts it to POST /v1/webhooks through
	// the SDK webhook route, party-signed and idempotent. A disabled
	// adapter reports ErrGatewayNotConfigured before any I/O.
	// Parameters: ctx bounds the call, to the recipient party, service
	// the listing name, userRef the peppered end-user hash, data the
	// plaintext payload to seal.
	// Returns: the mode-aware invoke result, or the error to render
	// through gateway.MapError. Never panics.
	Invoke(ctx context.Context, to, service, userRef string, data []byte) (*InvokeResult, error)
	// OpenReply opens a sync reply: a non-2xx provider status reports a
	// *ProviderStatusError naming only the status; a non-jose content
	// type fails closed; an application/jose body is opened with
	// envelope.OpenBound under the swapped expectations.
	// Parameters: ctx bounds the call, to the recipient party, service
	// the listing name, res the sync invoke result to open.
	// Returns: the opened reply data, or the error explaining the
	// rejection. Never panics.
	OpenReply(ctx context.Context, to, service string, res *InvokeResult) ([]byte, error)
}
