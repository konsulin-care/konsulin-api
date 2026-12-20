package testkit_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sessionRoles extracts the roles list from a fake session's access token
// payload.
func sessionRoles(payload map[string]interface{}) []interface{} {
	roles, _ := payload[constvars.SupertokenPayloadRolesKey].(map[string]interface{})
	if roles == nil {
		return nil
	}
	value, _ := roles[constvars.SupertokenPayloadRolesValueKey].([]interface{})
	return value
}

// TestSessionReaderRegisteredIdentity asserts that the fake session reader
// serves the configured uid, roles and active role for a registered identity.
func TestSessionReaderRegisteredIdentity(t *testing.T) {
	t.Parallel()

	reader := testkit.NewSessionReader(map[string]testkit.Identity{
		"practitioner": {
			UserID:     "user-42",
			Roles:      []string{constvars.KonsulinRolePatient, constvars.KonsulinRolePractitioner},
			ActiveRole: constvars.KonsulinRolePractitioner,
		},
	})

	req := httptest.NewRequest(http.MethodGet, "/fhir/Patient", nil)
	req.Header.Set(testkit.IdentityHeader, "practitioner")

	sess, err := reader.Get(req, httptest.NewRecorder(), false)
	require.NoError(t, err)
	require.NotNil(t, sess, "a registered identity must resolve a session")

	assert.Equal(t, "user-42", sess.GetUserID())
	payload := sess.GetAccessTokenPayload()
	assert.Equal(t, []interface{}{
		constvars.KonsulinRolePatient,
		constvars.KonsulinRolePractitioner,
	}, sessionRoles(payload))
	assert.Equal(t, constvars.KonsulinRolePractitioner, payload[constvars.SupertokenPayloadActiveRoleKey])
}

// TestSessionReaderAnonymous asserts that an unauthenticated request resolves
// no session and no error.
func TestSessionReaderAnonymous(t *testing.T) {
	t.Parallel()

	reader := testkit.NewSessionReader(map[string]testkit.Identity{
		"patient": {UserID: "user-1", Roles: []string{constvars.KonsulinRolePatient}},
	})

	for name, header := range map[string]string{
		"absent header":       "",
		"unregistered header": "ghost",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, "/fhir/Patient", nil)
			if header != "" {
				req.Header.Set(testkit.IdentityHeader, header)
			}
			sess, err := reader.Get(req, httptest.NewRecorder(), true)
			assert.NoError(t, err)
			assert.Nil(t, sess, "an unauthenticated request must resolve no session")
		})
	}
}

// TestWebhookClientRecordsAndToggles asserts that the fake gateway webhook
// client records Enqueue and Sync calls and honours its Enabled toggle and
// configured errors.
func TestWebhookClientRecordsAndToggles(t *testing.T) {
	t.Parallel()

	client := testkit.NewWebhookClient()
	assert.True(t, client.Enabled(), "a new fake webhook client is enabled")

	ctx := context.Background()
	require.NoError(t, client.Enqueue(ctx, "party-b", "clinic", "user-hash", []byte(`{"a":1}`)))
	client.SetSyncResult([]byte(`{"ok":true}`), nil)
	reply, err := client.Sync(ctx, "party-c", "lab", "", []byte(`{"b":2}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"ok":true}`, string(reply))

	calls := client.Calls()
	require.Len(t, calls, 2)
	assert.Equal(t, testkit.WebhookCall{
		Kind: testkit.WebhookEnqueue, To: "party-b", Service: "clinic",
		UserRef: "user-hash", Data: []byte(`{"a":1}`),
	}, calls[0])
	assert.Equal(t, testkit.WebhookCall{
		Kind: testkit.WebhookSync, To: "party-c", Service: "lab",
		UserRef: "", Data: []byte(`{"b":2}`),
	}, calls[1])
	assert.Len(t, client.CallsOfKind(testkit.WebhookSync), 1)

	boom := errors.New("boom")
	client.SetEnqueueError(boom)
	assert.ErrorIs(t, client.Enqueue(ctx, "party-b", "clinic", "", nil), boom)
	client.SetSyncResult(nil, boom)
	_, err = client.Sync(ctx, "party-b", "clinic", "", nil)
	assert.ErrorIs(t, err, boom)
	assert.Len(t, client.Calls(), 4, "failing calls are still recorded")

	client.SetEnabled(false)
	assert.False(t, client.Enabled())
	assert.ErrorIs(t, client.Enqueue(ctx, "party-b", "clinic", "", nil), contracts.ErrGatewayNotConfigured)
	_, err = client.Sync(ctx, "party-b", "clinic", "", nil)
	assert.ErrorIs(t, err, contracts.ErrGatewayNotConfigured)
	assert.Len(t, client.Calls(), 4, "a disabled client records nothing")
}

// TestWebhookClientInvoke asserts that the fake gateway webhook client
// Invoke resolves modes per service or from the scripted reply, records the
// matching call and fails closed when disabled.
func TestWebhookClientInvoke(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("async by default", func(t *testing.T) {
		t.Parallel()
		client := testkit.NewWebhookClient()
		res, err := client.Invoke(ctx, "party-b", "clinic", "user-hash", []byte(`{"a":1}`))
		require.NoError(t, err)
		require.NotNil(t, res)
		assert.Equal(t, "async", res.Mode)
		assert.Regexp(t, `^wh-[0-9]+$`, res.WebhookID)
		calls := client.CallsOfKind(testkit.WebhookEnqueue)
		require.Len(t, calls, 1)
		assert.Equal(t, "party-b", calls[0].To)
		assert.Equal(t, "user-hash", calls[0].UserRef)
		assert.Equal(t, []byte(`{"a":1}`), calls[0].Data)
	})

	t.Run("sync when scripted", func(t *testing.T) {
		t.Parallel()
		client := testkit.NewWebhookClient()
		client.SetSyncResult([]byte(`{"ok":true}`), nil)
		res, err := client.Invoke(ctx, "party-c", "lab", "", []byte(`{"b":2}`))
		require.NoError(t, err)
		require.NotNil(t, res)
		assert.Equal(t, "sync", res.Mode)
		assert.Equal(t, 200, res.Status)
		assert.Equal(t, "application/jose", res.ContentType)
		assert.JSONEq(t, `{"ok":true}`, string(res.Body))
		assert.Len(t, client.CallsOfKind(testkit.WebhookSync), 1)
	})

	t.Run("sync via service mode", func(t *testing.T) {
		t.Parallel()
		client := testkit.NewWebhookClient()
		client.SetServiceMode("lab", "sync")
		res, err := client.Invoke(ctx, "party-c", "lab", "", nil)
		require.NoError(t, err)
		require.NotNil(t, res)
		assert.Equal(t, "sync", res.Mode)
		assert.Equal(t, 200, res.Status)
		assert.Equal(t, "application/jose", res.ContentType)
		assert.Len(t, client.CallsOfKind(testkit.WebhookSync), 1)
	})

	t.Run("errors still record", func(t *testing.T) {
		t.Parallel()
		client := testkit.NewWebhookClient()
		boom := errors.New("boom")
		client.SetEnqueueError(boom)
		_, err := client.Invoke(ctx, "party-b", "clinic", "", nil)
		assert.ErrorIs(t, err, boom)
		client.SetSyncResult(nil, boom)
		_, err = client.Invoke(ctx, "party-b", "clinic", "", nil)
		assert.ErrorIs(t, err, boom)
		assert.Len(t, client.Calls(), 2)
	})

	t.Run("disabled records nothing", func(t *testing.T) {
		t.Parallel()
		client := testkit.NewWebhookClient()
		client.SetEnabled(false)
		res, err := client.Invoke(ctx, "party-b", "clinic", "", nil)
		assert.ErrorIs(t, err, contracts.ErrGatewayNotConfigured)
		assert.Nil(t, res)
		assert.Empty(t, client.Calls())
	})
}

// TestWebhookClientOpenReply asserts that the fake OpenReply relays the body
// as-is for a 2xx status and reports a ProviderStatusError otherwise.
func TestWebhookClientOpenReply(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	client := testkit.NewWebhookClient()

	body, err := client.OpenReply(ctx, "party-c", "lab", &contracts.InvokeResult{
		Status: 200, ContentType: "text/plain", Body: []byte(`{"raw":true}`),
	})
	require.NoError(t, err)
	assert.Equal(t, `{"raw":true}`, string(body))

	_, err = client.OpenReply(ctx, "party-c", "lab", &contracts.InvokeResult{Status: 422, Body: []byte(`{"e":1}`)})
	var statusErr *contracts.ProviderStatusError
	require.ErrorAs(t, err, &statusErr)
	assert.Equal(t, 422, statusErr.Status)
}

// TestGatewayStatusStates asserts the three fake gateway status presets.
func TestGatewayStatusStates(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		status   contracts.GatewayStatus
		enabled  bool
		enrolled bool
	}{
		"disabled":             {status: testkit.DisabledGateway(), enabled: false, enrolled: false},
		"enabled not enrolled": {status: testkit.UnenrolledGateway(), enabled: true, enrolled: false},
		"enabled and enrolled": {status: testkit.EnrolledGateway(), enabled: true, enrolled: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.enabled, tc.status.Enabled())
			assert.Equal(t, tc.enrolled, tc.status.Enrolled())
		})
	}
}

// TestMagicLinkSenderCaptures asserts that the fake magic-link sender records
// url and email and can be switched to fail with ErrMagicLinkUnavailable.
func TestMagicLinkSenderCaptures(t *testing.T) {
	t.Parallel()

	sender := testkit.NewMagicLinkSender()
	ctx := context.Background()
	in := contracts.SendMagicLinkInput{URL: "https://app.test/auth/magic?token=abc", Email: "a@example.test"}

	require.NoError(t, sender.SendMagicLink(ctx, in))
	assert.Equal(t, []contracts.SendMagicLinkInput{in}, sender.Inputs())
	last, ok := sender.Last()
	require.True(t, ok)
	assert.Equal(t, in.URL, last.URL)
	assert.Equal(t, in.Email, last.Email)

	sender.SetError(contracts.ErrMagicLinkUnavailable)
	err := sender.SendMagicLink(ctx, contracts.SendMagicLinkInput{
		URL: "https://app.test/auth/magic?token=def", Email: "b@example.test",
	})
	assert.ErrorIs(t, err, contracts.ErrMagicLinkUnavailable)
	assert.Len(t, sender.Inputs(), 2, "a failing send is still recorded")

	sender.SetError(nil)
	assert.NoError(t, sender.SendMagicLink(ctx, in))
}
