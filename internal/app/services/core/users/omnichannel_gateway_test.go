package users

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/federation"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// gatewayInvokeCall records one gateway Invoke invocation for assertions.
type gatewayInvokeCall struct {
	to      string
	service string
	userRef string
	data    []byte
}

// gatewayOpenReplyCall records one gateway OpenReply invocation.
type gatewayOpenReplyCall struct {
	to      string
	service string
	res     *contracts.InvokeResult
}

// fakeGatewayWebhookClient is an in-memory GatewayWebhookClient: it records
// Invoke/OpenReply calls and answers with the configured result and reply, so
// no gateway I/O runs.
type fakeGatewayWebhookClient struct {
	enabled   bool
	invokes   []gatewayInvokeCall
	opens     []gatewayOpenReplyCall
	result    *contracts.InvokeResult
	reply     []byte
	invokeErr error
	openErr   error
}

// Invoke records the invocation and returns the configured result or error.
func (f *fakeGatewayWebhookClient) Invoke(_ context.Context, to, service, userRef string, data []byte) (*contracts.InvokeResult, error) {
	f.invokes = append(f.invokes, gatewayInvokeCall{to: to, service: service, userRef: userRef, data: data})
	if f.invokeErr != nil {
		return nil, f.invokeErr
	}
	return f.result, nil
}

// OpenReply records the reply opening and returns the configured reply or error.
func (f *fakeGatewayWebhookClient) OpenReply(_ context.Context, to, service string, res *contracts.InvokeResult) ([]byte, error) {
	f.opens = append(f.opens, gatewayOpenReplyCall{to: to, service: service, res: res})
	if f.openErr != nil {
		return nil, f.openErr
	}
	return f.reply, nil
}

// Enabled reports the configured gateway availability.
func (f *fakeGatewayWebhookClient) Enabled() bool { return f.enabled }

// TestCallWebhookSvcKonsulinOmnichannel_GatewaySync pins the first contract
// line: profile sync invokes automation/modify-profile through the gateway
// WebhookInvoker (data = the existing body, user_ref = the user's peppered
// hash), opens the sync reply and parses the chatwoot id.
func TestCallWebhookSvcKonsulinOmnichannel_GatewaySync(t *testing.T) {
	// Isolate the pepper loader: no sealed artifact, APP_PEPPER fallback only.
	t.Setenv("APP_DATA_DIR", t.TempDir())
	t.Setenv("APP_PEPPER", "0123456789abcdef0123456789abcdef")

	syncResult := &contracts.InvokeResult{Mode: "sync", Status: 200, Body: []byte(`sealed`)}
	fake := &fakeGatewayWebhookClient{
		enabled: true,
		result:  syncResult,
		reply:   []byte(`[{"chatwoot_id":42,"email":"person@example.com","phoneNumber":"+6281234567890"}]`),
	}
	uc := &userUsecase{
		UserFHIRInitializerDeps: UserFHIRInitializerDeps{
			Logger:                   zap.NewNop(),
			GatewayWebhooks:          fake,
			GatewayAutomationPartyID: "pty-automation",
		},
	}

	out, err := uc.callWebhookSvcKonsulinOmnichannel(context.Background(), callWebhookSvcKonsulinOmnichannelInput{
		Email:    "person@example.com",
		Username: "person",
		Phone:    "6281234567890",
	})
	require.NoError(t, err)
	assert.Equal(t, 42, out.ChatwootID, "the chatwoot id must come from the gateway reply")
	assert.Equal(t, "person@example.com", out.Email)
	assert.Equal(t, "+6281234567890", out.PhoneNumber)

	require.Len(t, fake.invokes, 1, "exactly one invoke invocation must happen")
	call := fake.invokes[0]
	assert.Equal(t, "pty-automation", call.to, "the invoke must target the automation party")
	assert.Equal(t, "modify-profile", call.service, "the invoke must list the automation modify-profile listing")

	expectedRef, err := federation.UserRef("person@example.com", "6281234567890")
	require.NoError(t, err)
	assert.NotEmpty(t, call.userRef, "user_ref must be the peppered end-user hash")
	assert.Equal(t, expectedRef, call.userRef)

	var payload struct {
		Email string `json:"email"`
		Name  string `json:"name"`
		Phone string `json:"phoneNumber"`
	}
	require.NoError(t, json.Unmarshal(call.data, &payload), "data must be the existing body")
	assert.Equal(t, "person@example.com", payload.Email)
	assert.Equal(t, "person", payload.Name)
	assert.Equal(t, "+6281234567890", payload.Phone)

	require.Len(t, fake.opens, 1, "a sync outcome must open the reply")
	assert.Equal(t, "pty-automation", fake.opens[0].to)
	assert.Equal(t, "modify-profile", fake.opens[0].service)
	assert.Same(t, syncResult, fake.opens[0].res)
}

// TestCallWebhookSvcKonsulinOmnichannel_AsyncSkippedAndProfileCreated pins the
// second contract line: an async modify-profile outcome returns an error
// wrapping contracts.ErrUnexpectedInvokeMode, is logged by the fallback, and
// profile creation still succeeds without a chatwoot identifier.
func TestCallWebhookSvcKonsulinOmnichannel_AsyncSkippedAndProfileCreated(t *testing.T) {
	t.Setenv("APP_DATA_DIR", t.TempDir())
	t.Setenv("APP_PEPPER", "0123456789abcdef0123456789abcdef")

	core, observed := observer.New(zap.ErrorLevel)
	fake := &fakeGatewayWebhookClient{
		enabled: true,
		result:  &contracts.InvokeResult{Mode: "async", WebhookID: "wh-async-1"},
	}
	uc := &userUsecase{
		UserFHIRInitializerDeps: UserFHIRInitializerDeps{
			Logger:                   zap.New(core),
			GatewayWebhooks:          fake,
			GatewayAutomationPartyID: "pty-automation",
		},
	}

	_, err := uc.callChatwootWithFallback(context.Background(), "person@example.com", "6281234567890", "person")
	require.Error(t, err)
	assert.True(t, errors.Is(err, contracts.ErrUnexpectedInvokeMode), "async outcome must wrap ErrUnexpectedInvokeMode")
	assert.Empty(t, fake.opens, "an async outcome must not open a reply")
	require.NotEmpty(t, observed.All(), "the async outcome must be logged by the fallback")

	patClient := new(MockPatientFhirClient)
	created := &fhir_dto.Patient{ResourceType: "Patient", ID: "pat-1"}
	patClient.On("CreatePatient", mock.Anything, mock.Anything).Return(created, nil)
	uc.PatientFhirClient = patClient

	out, err := uc.createNewPatient(context.Background(), "person@example.com", "6281234567890", "st-1")
	require.NoError(t, err, "profile creation must still succeed after an async outcome")
	require.NotNil(t, out)
	patClient.AssertExpectations(t)

	require.Len(t, patClient.Calls, 1)
	createdReq, ok := patClient.Calls[0].Arguments.Get(1).(*fhir_dto.Patient)
	require.True(t, ok)
	require.Len(t, createdReq.Identifier, 1, "an async outcome must not attach a chatwoot identifier")
	assert.Equal(t, "st-1", createdReq.Identifier[0].Value)
}

// TestCallWebhookSvcKonsulinOmnichannel_SkippedWhenGatewayUnavailable pins
// the skip behavior: profile sync is skipped without error when the gateway is
// disabled or the automation party is unset — no gateway Invoke happens, and
// the legacy forwarder path (removed in T42B) cannot run either.
func TestCallWebhookSvcKonsulinOmnichannel_SkippedWhenGatewayUnavailable(t *testing.T) {
	cases := []struct {
		name   string
		client *fakeGatewayWebhookClient
		party  string
	}{
		{name: "gateway disabled", client: &fakeGatewayWebhookClient{enabled: false}, party: "pty-automation"},
		{name: "automation party unset", client: &fakeGatewayWebhookClient{enabled: true}, party: ""},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			uc := &userUsecase{
				UserFHIRInitializerDeps: UserFHIRInitializerDeps{
					Logger:                   zap.NewNop(),
					GatewayWebhooks:          tt.client,
					GatewayAutomationPartyID: tt.party,
				},
			}

			out, err := uc.callWebhookSvcKonsulinOmnichannel(context.Background(), callWebhookSvcKonsulinOmnichannelInput{
				Email: "person@example.com",
			})
			require.NoError(t, err, "a skipped profile sync must not surface an error")
			assert.Zero(t, out.ChatwootID, "a skipped profile sync returns the zero output")
			assert.Empty(t, tt.client.invokes, "no gateway invoke may happen")
		})
	}
}
