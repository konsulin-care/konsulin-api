package controllers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/middlewares"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/supertokens/supertokens-golang/recipe/session/sessmodels"
	"go.uber.org/zap"
)

// controllerFakeSessionReader returns a fixed session container and records calls.
type controllerFakeSessionReader struct {
	sess  sessmodels.SessionContainer
	err   error
	calls int
}

// Get returns the configured session and error.
func (f *controllerFakeSessionReader) Get(_ *http.Request, _ http.ResponseWriter, _ bool) (sessmodels.SessionContainer, error) {
	f.calls++
	return f.sess, f.err
}

// TestSetActiveRoleUsesInjectedSessionReader asserts that AuthController resolves
// its session through the injected reader and merges the active role into it.
func TestSetActiveRoleUsesInjectedSessionReader(t *testing.T) {
	var merged map[string]interface{}
	sess := &sessmodels.TypeSessionContainer{
		GetAccessTokenPayload: func() map[string]interface{} {
			return buildRolesPayload([]string{constvars.KonsulinRolePatient, constvars.KonsulinRolePractitioner})
		},
		MergeIntoAccessTokenPayload: func(update map[string]interface{}) error {
			merged = update
			return nil
		},
	}
	reader := &controllerFakeSessionReader{sess: sess}
	ctrl := &AuthController{Log: zap.NewNop(), Sessions: reader}

	req := httptest.NewRequest(http.MethodPost, "/auth/active-role", strings.NewReader(`{"role":"Patient"}`))
	req = req.WithContext(context.WithValue(req.Context(), constvars.CONTEXT_REQUEST_ID_KEY, "req-1"))
	rec := httptest.NewRecorder()

	ctrl.SetActiveRole(rec, req)

	assert.Equal(t, 1, reader.calls, "the injected reader must resolve the session")
	assert.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, merged)
	assert.Equal(t, constvars.KonsulinRolePatient, merged[constvars.SupertokenPayloadActiveRoleKey])
}

// TestAuthControllerSessionReaderFallback asserts that a nil reader falls back
// to the same SuperTokens-backed reader the middlewares package exposes.
func TestAuthControllerSessionReaderFallback(t *testing.T) {
	ctrl := &AuthController{Log: zap.NewNop()}

	fallback := ctrl.sessions()
	require.NotNil(t, fallback)
	assert.Equal(t,
		reflect.TypeOf(middlewares.DefaultSessionReader()),
		reflect.TypeOf(fallback),
		"a nil reader must fall back to the SuperTokens-backed reader",
	)

	ctrl.Sessions = &controllerFakeSessionReader{}
	assert.IsType(t, &controllerFakeSessionReader{}, ctrl.sessions(),
		"an injected reader must be used as-is")
}
