package middlewares

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/supertokens/supertokens-golang/recipe/session/sessmodels"
	"go.uber.org/zap"
)

// fakeSessionReader returns a fixed session container and error.
type fakeSessionReader struct {
	sess sessmodels.SessionContainer
	err  error
}

// Get returns the configured session and error, recording no SuperTokens call.
func (f *fakeSessionReader) Get(_ *http.Request, _ http.ResponseWriter, _ bool) (sessmodels.SessionContainer, error) {
	return f.sess, f.err
}

// fakeSessionContainer builds a session container with uid and access token payload.
func fakeSessionContainer(uid string, payload map[string]interface{}) sessmodels.SessionContainer {
	return &sessmodels.TypeSessionContainer{
		GetUserID: func() string { return uid },
		GetAccessTokenPayload: func() map[string]interface{} {
			return payload
		},
	}
}

// TestNewMiddlewaresWiresSessionReader asserts that NewMiddlewares sets the
// SuperTokens-backed reader and that a struct-literal Middlewares with a nil
// reader falls back to the same default.
func TestNewMiddlewaresWiresSessionReader(t *testing.T) {
	logger := setupEnforcerTest(t)
	mw := NewMiddlewares(MiddlewaresDeps{Logger: logger, InternalConfig: newTestConfig("")})

	assert.IsType(t, supertokensSessions{}, mw.Sessions,
		"NewMiddlewares must wire the SuperTokens-backed reader")

	literal := &Middlewares{}
	assert.IsType(t, supertokensSessions{}, literal.sessions(),
		"a nil reader must fall back to the SuperTokens-backed reader")
}

// TestSessionOptionalInjectedSession asserts that SessionOptional derives uid,
// roles and active role from the injected reader's session.
func TestSessionOptionalInjectedSession(t *testing.T) {
	payload := map[string]interface{}{
		constvars.SupertokenPayloadRolesKey: map[string]interface{}{
			constvars.SupertokenPayloadRolesValueKey: []interface{}{"Patient", "Practitioner"},
		},
		constvars.SupertokenPayloadActiveRoleKey: "Practitioner",
	}
	reader := &fakeSessionReader{sess: fakeSessionContainer("user-42", payload)}
	mw := &Middlewares{Log: zap.NewNop(), Sessions: reader}

	var gotUID string
	var gotRoles []string
	var gotActive string
	handler := mw.SessionOptional(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		gotUID, _ = r.Context().Value(keyUID).(string)
		gotRoles, _ = r.Context().Value(keyRoles).([]string)
		gotActive, _ = r.Context().Value(keyActiveRole).(string)
	}))

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/fhir/Patient", nil))

	assert.Equal(t, "user-42", gotUID)
	assert.Equal(t, []string{"Patient", "Practitioner"}, gotRoles)
	assert.Equal(t, "Practitioner", gotActive)
}

// TestSessionOptionalAnonymousFallback asserts that SessionOptional yields the
// Guest anonymous identity when the injected reader returns no session.
func TestSessionOptionalAnonymousFallback(t *testing.T) {
	reader := &fakeSessionReader{}
	mw := &Middlewares{Log: zap.NewNop(), Sessions: reader}

	var gotUID string
	var gotRoles []string
	var hasActive bool
	handler := mw.SessionOptional(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		gotUID, _ = r.Context().Value(keyUID).(string)
		gotRoles, _ = r.Context().Value(keyRoles).([]string)
		_, hasActive = r.Context().Value(keyActiveRole).(string)
	}))

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/fhir/Patient", nil))

	require.Equal(t, "anonymous", gotUID)
	assert.Equal(t, []string{constvars.KonsulinRoleGuest}, gotRoles)
	assert.False(t, hasActive, "anonymous session must not set an active role")
}
