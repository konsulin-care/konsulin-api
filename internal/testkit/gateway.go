package testkit

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
)

// WebhookKind labels a recorded gateway webhook invocation.
type WebhookKind string

const (
	// WebhookEnqueue is an Enqueue (async) invocation.
	WebhookEnqueue WebhookKind = "enqueue"
	// WebhookSync is a Sync (inline) invocation.
	WebhookSync WebhookKind = "sync"
)

// WebhookCall is one recorded Enqueue or Sync invocation.
type WebhookCall struct {
	// Kind is WebhookEnqueue or WebhookSync.
	Kind WebhookKind
	// To is the recipient party.
	To string
	// Service is the listing name.
	Service string
	// UserRef is the peppered end-user hash ("" when not user-scoped).
	UserRef string
	// Data is the plaintext payload handed to the fake.
	Data []byte
}

// WebhookClient is a recording contracts.WebhookClient and
// contracts.WebhookInvoker. It seals nothing and contacts no gateway: it
// records every call and returns the configured replies. A disabled client
// reports contracts.ErrGatewayNotConfigured before any work, mirroring the
// real adapter.
type WebhookClient struct {
	mu sync.Mutex

	enabled     bool
	calls       []WebhookCall
	enqueueErr  error
	syncErr     error
	syncReply   []byte
	syncSet     bool
	modes       map[string]string
	webhookSeq  int
	statusErr   error
	statusState string
}

// NewWebhookClient builds an enabled, error-free fake webhook client.
// Returns: the fake.
func NewWebhookClient() *WebhookClient {
	return &WebhookClient{enabled: true}
}

// SetEnabled toggles the fake between enabled and disabled.
// Parameters: enabled is the new state.
func (c *WebhookClient) SetEnabled(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.enabled = enabled
}

// Enabled reports the configured state.
// Returns: whether the fake accepts webhook calls.
func (c *WebhookClient) Enabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enabled
}

// SetEnqueueError makes Enqueue return err after recording the call.
// Parameters: err is the error to return (nil clears it).
func (c *WebhookClient) SetEnqueueError(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.enqueueErr = err
}

// SetSyncResult configures Sync's reply. Sync records the call, then
// returns reply and err. Scripting a sync result also makes Invoke default
// to sync mode for services without an explicit SetServiceMode.
// Parameters: reply is the opened reply data, err the error to return.
func (c *WebhookClient) SetSyncResult(reply []byte, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.syncReply = reply
	c.syncErr = err
	c.syncSet = true
}

// SetServiceMode pins the Invoke mode for one service.
// Parameters: service is the listing name, mode is "sync" or "async".
func (c *WebhookClient) SetServiceMode(service, mode string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.modes == nil {
		c.modes = make(map[string]string)
	}
	c.modes[service] = mode
}

// Enqueue records one async invocation. Implements contracts.WebhookClient.
// Parameters: ctx is ignored, to the recipient party, service the listing
// name, userRef the peppered end-user hash, data the plaintext payload.
// Returns: contracts.ErrGatewayNotConfigured when disabled, otherwise the
// configured enqueue error or nil.
func (c *WebhookClient) Enqueue(_ context.Context, to, service, userRef string, data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.enabled {
		return contracts.ErrGatewayNotConfigured
	}
	c.calls = append(c.calls, WebhookCall{
		Kind: WebhookEnqueue, To: to, Service: service,
		UserRef: userRef, Data: append([]byte(nil), data...),
	})
	return c.enqueueErr
}

// Sync records one inline invocation. Implements contracts.WebhookClient.
// Parameters: ctx is ignored, to the recipient party, service the listing
// name, userRef the peppered end-user hash, data the plaintext payload.
// Returns: contracts.ErrGatewayNotConfigured when disabled, otherwise the
// configured reply and sync error.
func (c *WebhookClient) Sync(_ context.Context, to, service, userRef string, data []byte) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.enabled {
		return nil, contracts.ErrGatewayNotConfigured
	}
	c.calls = append(c.calls, WebhookCall{
		Kind: WebhookSync, To: to, Service: service,
		UserRef: userRef, Data: append([]byte(nil), data...),
	})
	return append([]byte(nil), c.syncReply...), c.syncErr
}

// Invoke records one mode-agnostic invocation and returns the configured
// result. Implements contracts.WebhookInvoker.
// Parameters: ctx is ignored, to the recipient party, service the listing
// name, userRef the peppered end-user hash, data the plaintext payload.
// Returns: contracts.ErrGatewayNotConfigured when disabled, otherwise the
// configured error or a mode-aware invoke result.
func (c *WebhookClient) Invoke(_ context.Context, to, service, userRef string, data []byte) (*contracts.InvokeResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.enabled {
		return nil, contracts.ErrGatewayNotConfigured
	}
	mode := c.modes[service]
	if mode == "" {
		if c.syncSet {
			mode = string(WebhookSync)
		} else {
			mode = "async"
		}
	}
	if mode == string(WebhookSync) {
		c.calls = append(c.calls, WebhookCall{
			Kind: WebhookSync, To: to, Service: service,
			UserRef: userRef, Data: append([]byte(nil), data...),
		})
		if c.syncErr != nil {
			return nil, c.syncErr
		}
		return &contracts.InvokeResult{
			Mode:        string(WebhookSync),
			Status:      200,
			ContentType: "application/jose",
			Body:        append([]byte(nil), c.syncReply...),
		}, nil
	}
	c.calls = append(c.calls, WebhookCall{
		Kind: WebhookEnqueue, To: to, Service: service,
		UserRef: userRef, Data: append([]byte(nil), data...),
	})
	if c.enqueueErr != nil {
		return nil, c.enqueueErr
	}
	c.webhookSeq++
	return &contracts.InvokeResult{
		Mode:      "async",
		WebhookID: fmt.Sprintf("wh-%d", c.webhookSeq),
	}, nil
}

// OpenReply returns the sync result body as-is: the fake seals nothing. A
// non-2xx status reports a *contracts.ProviderStatusError. Implements
// contracts.WebhookInvoker.
// Parameters: ctx is ignored, to the recipient party, service the listing
// name, res the sync invoke result.
// Returns: the raw body, contracts.ErrGatewayNotConfigured when disabled,
// or a *contracts.ProviderStatusError for a non-2xx status.
func (c *WebhookClient) OpenReply(_ context.Context, _, _ string, res *contracts.InvokeResult) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.enabled {
		return nil, contracts.ErrGatewayNotConfigured
	}
	if res == nil {
		return nil, errors.New("testkit: open reply: nil invoke result")
	}
	if res.Status < 200 || res.Status > 299 {
		return nil, &contracts.ProviderStatusError{Status: res.Status}
	}
	return append([]byte(nil), res.Body...), nil
}

// SetStatusResult configures Status's reply.
// Parameters: state is the delivery state to report, err the error to return.
func (c *WebhookClient) SetStatusResult(state string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.statusState = state
	c.statusErr = err
}

// Status reports the configured delivery state. Implements
// contracts.WebhookClient.
// Parameters: ctx is ignored, id the enqueued webhook id.
// Returns: contracts.ErrGatewayNotConfigured when disabled, otherwise the
// configured state and status error.
func (c *WebhookClient) Status(_ context.Context, _ string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.enabled {
		return "", contracts.ErrGatewayNotConfigured
	}
	return c.statusState, c.statusErr
}

// Calls returns a copy of every recorded invocation in call order.
// Returns: the recorded calls.
func (c *WebhookClient) Calls() []WebhookCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]WebhookCall, len(c.calls))
	copy(out, c.calls)
	return out
}

// CallsOfKind returns the recorded invocations of one kind in call order.
// Parameters: kind is WebhookEnqueue or WebhookSync.
// Returns: the matching calls.
func (c *WebhookClient) CallsOfKind(kind WebhookKind) []WebhookCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []WebhookCall
	for _, call := range c.calls {
		if call.Kind == kind {
			out = append(out, call)
		}
	}
	return out
}

// Reset forgets every recorded invocation, per-service modes and scripted
// replies/errors.
func (c *WebhookClient) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = nil
	c.modes = nil
	c.syncSet = false
	c.syncReply = nil
	c.syncErr = nil
	c.enqueueErr = nil
	c.webhookSeq = 0
	c.statusErr = nil
	c.statusState = ""
}

// GatewayStatus is a configurable contracts.GatewayStatus.
type GatewayStatus struct {
	// EnabledValue is served by Enabled.
	EnabledValue bool
	// EnrolledValue is served by Enrolled.
	EnrolledValue bool
}

// Enabled reports whether the gateway is configured.
// Returns: the configured EnabledValue.
func (s GatewayStatus) Enabled() bool { return s.EnabledValue }

// Enrolled reports whether the subject is enrolled.
// Returns: the configured EnrolledValue.
func (s GatewayStatus) Enrolled() bool { return s.EnrolledValue }

// DisabledGateway returns a status for a standalone deployment.
// Returns: disabled and not enrolled.
func DisabledGateway() GatewayStatus {
	return GatewayStatus{EnabledValue: false, EnrolledValue: false}
}

// UnenrolledGateway returns a status for an enabled gateway whose party has
// not completed enrollment.
// Returns: enabled and not enrolled.
func UnenrolledGateway() GatewayStatus {
	return GatewayStatus{EnabledValue: true, EnrolledValue: false}
}

// EnrolledGateway returns a status for an enabled, enrolled gateway.
// Returns: enabled and enrolled.
func EnrolledGateway() GatewayStatus {
	return GatewayStatus{EnabledValue: true, EnrolledValue: true}
}

// Compile-time proof that the fakes satisfy the contracts seams.
var (
	_ contracts.WebhookClient  = (*WebhookClient)(nil)
	_ contracts.WebhookInvoker = (*WebhookClient)(nil)
	_ contracts.GatewayStatus  = GatewayStatus{}
)
