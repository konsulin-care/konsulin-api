package auth

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/config"
	"github.com/konsulin-care/konsulin-api/internal/app/contracts"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gatewayInvokeCall records one Invoke invocation on the fake client.
type gatewayInvokeCall struct {
	to      string
	service string
	userRef string
	payload []byte
}

// fakeGatewayWebhookClient is an in-memory GatewayWebhookClient: it records
// Invoke calls and reports the configured result, error and enabled flag.
type fakeGatewayWebhookClient struct {
	enabled bool
	calls   []gatewayInvokeCall
	result  *contracts.InvokeResult
	err     error
}

// Invoke records the call and returns the configured result and error.
func (f *fakeGatewayWebhookClient) Invoke(_ context.Context, to, service, userRef string, data []byte) (*contracts.InvokeResult, error) {
	f.calls = append(f.calls, gatewayInvokeCall{
		to:      to,
		service: service,
		userRef: userRef,
		payload: append([]byte(nil), data...),
	})
	return f.result, f.err
}

// OpenReply is unused by the sender; it satisfies contracts.WebhookInvoker.
func (f *fakeGatewayWebhookClient) OpenReply(context.Context, string, string, *contracts.InvokeResult) ([]byte, error) {
	return nil, nil
}

// Enabled reports the configured gateway state.
func (f *fakeGatewayWebhookClient) Enabled() bool { return f.enabled }

// TestGatewayMagicLinkSender_EnqueuesToAutomationParty verifies the first
// contract line: SendMagicLink invokes send-magiclink on the automation
// party with the link, expiry and either the email or the phone number.
func TestGatewayMagicLinkSender_EnqueuesToAutomationParty(t *testing.T) {
	tests := []struct {
		name    string
		in      contracts.SendMagicLinkInput
		wantKey string
		wantVal string
		// otherKey is the contact key that must be absent from the payload.
		otherKey string
	}{
		{
			name: "email destination",
			in: contracts.SendMagicLinkInput{
				URL:   "https://app.example/magic?token=abc",
				Email: "user@example.com",
			},
			wantKey:  "email",
			wantVal:  "user@example.com",
			otherKey: "phoneNumber",
		},
		{
			name: "phone destination",
			in: contracts.SendMagicLinkInput{
				URL:   "https://app.example/magic?token=abc",
				Phone: "628111111111",
			},
			wantKey:  "phoneNumber",
			wantVal:  "628111111111",
			otherKey: "email",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &fakeGatewayWebhookClient{
				enabled: true,
				result:  &contracts.InvokeResult{Mode: "async", WebhookID: "wh-1"},
			}
			sender := NewGatewayMagicLinkSender(client, config.AppGateway{
				Enabled:           true,
				AutomationPartyID: "01HZAUTOMATIONPARTY0000000",
			})

			err := sender.SendMagicLink(context.Background(), tt.in)
			require.NoError(t, err)

			require.Len(t, client.calls, 1, "exactly one invoke expected")
			call := client.calls[0]
			assert.Equal(t, "01HZAUTOMATIONPARTY0000000", call.to, "invoke must target the automation party")
			assert.Equal(t, "send-magiclink", call.service, "invoke must use the send-magiclink listing")
			assert.Empty(t, call.userRef, "magiclink listing is party-scoped, user_ref stays empty")

			var payload map[string]any
			require.NoError(t, json.Unmarshal(call.payload, &payload))
			assert.Equal(t, tt.in.URL, payload["url"], "payload must carry the link")
			assert.Equal(t, float64(15), payload["exp"], "payload must carry the 15 minute expiry")
			assert.Equal(t, tt.wantVal, payload[tt.wantKey], "payload must carry the destination")
			_, hasOther := payload[tt.otherKey]
			assert.False(t, hasOther, "payload must not carry both contact fields")
		})
	}
}

// TestGatewayMagicLinkSender_Outcome verifies the second and third contract
// lines: async outcomes and 2xx sync outcomes return nil, while non-2xx sync
// outcomes return an error wrapping *contracts.ProviderStatusError.
func TestGatewayMagicLinkSender_Outcome(t *testing.T) {
	tests := []struct {
		name       string
		result     *contracts.InvokeResult
		wantStatus int
		wantErr    bool
	}{
		{
			name:   "async outcome returns nil",
			result: &contracts.InvokeResult{Mode: "async", WebhookID: "wh-1"},
		},
		{
			name:   "sync 2xx outcome returns nil",
			result: &contracts.InvokeResult{Mode: "sync", Status: 202},
		},
		{
			name:       "sync non-2xx outcome returns provider status error",
			result:     &contracts.InvokeResult{Mode: "sync", Status: 500},
			wantStatus: 500,
			wantErr:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &fakeGatewayWebhookClient{enabled: true, result: tt.result}
			sender := NewGatewayMagicLinkSender(client, config.AppGateway{
				Enabled:           true,
				AutomationPartyID: "01HZAUTOMATIONPARTY0000000",
			})

			err := sender.SendMagicLink(context.Background(), contracts.SendMagicLinkInput{
				URL:   "https://app.example/magic?token=abc",
				Email: "user@example.com",
			})

			if !tt.wantErr {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			var statusErr *contracts.ProviderStatusError
			assert.True(t, errors.As(err, &statusErr), "error must wrap *contracts.ProviderStatusError")
			if statusErr != nil {
				assert.Equal(t, tt.wantStatus, statusErr.Status)
			}
		})
	}
}

// TestGatewayMagicLinkSender_UnavailableWhenDisabledOrAutomationUnset
// verifies the second contract line: SendMagicLink returns
// contracts.ErrMagicLinkUnavailable (and invokes nothing) when the gateway
// is disabled or APP_AUTOMATION_PARTY_ID is unset.
func TestGatewayMagicLinkSender_UnavailableWhenDisabledOrAutomationUnset(t *testing.T) {
	tests := []struct {
		name    string
		client  *fakeGatewayWebhookClient
		gateway config.AppGateway
	}{
		{
			name:   "gateway disabled",
			client: &fakeGatewayWebhookClient{enabled: false},
			gateway: config.AppGateway{
				Enabled:           false,
				AutomationPartyID: "01HZAUTOMATIONPARTY0000000",
			},
		},
		{
			name:   "automation party unset",
			client: &fakeGatewayWebhookClient{enabled: true},
			gateway: config.AppGateway{
				Enabled:           true,
				AutomationPartyID: "",
			},
		},
		{
			name:   "automation party whitespace only",
			client: &fakeGatewayWebhookClient{enabled: true},
			gateway: config.AppGateway{
				Enabled:           true,
				AutomationPartyID: "   ",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sender := NewGatewayMagicLinkSender(tt.client, tt.gateway)

			err := sender.SendMagicLink(context.Background(), contracts.SendMagicLinkInput{
				URL:   "https://app.example/magic?token=abc",
				Email: "user@example.com",
			})

			require.Error(t, err)
			assert.ErrorIs(t, err, contracts.ErrMagicLinkUnavailable)
			assert.Empty(t, tt.client.calls, "no invoke may happen when delivery is unavailable")
		})
	}
}
