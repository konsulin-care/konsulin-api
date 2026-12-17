package middlewares

import (
	"context"
	"crypto/subtle"
	"net/http"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
	"github.com/konsulin-care/konsulin-api/internal/pkg/utils"

	"go.uber.org/zap"
)

const HeaderAPIKey = "x-api-key"

// validAPIKey reports whether got equals the configured want key. An empty
// configured key never matches. The raw key bytes are compared in constant
// time; a length mismatch is rejected up front, which only reveals the
// configured key's length.
func validAPIKey(got, want string) bool {
	if want == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// rejectAPIKey logs a warning with request metadata and writes an error
// response for a bad API key.
func (m *Middlewares) rejectAPIKey(r *http.Request, w http.ResponseWriter, message string, err error) {
	m.Log.Warn(message,
		zap.String(constvars.LoggingClientIPKey, m.apiKeyLimitKey(r)),
		zap.String(constvars.LoggingRemoteAddrKey, r.RemoteAddr),
		zap.String("endpoint", r.URL.Path),
		zap.String("method", r.Method),
		zap.String("user_agent", r.UserAgent()))
	utils.BuildErrorResponse(m.Log, w, err)
}

// ContextAPIKeyAuth is the context key for API key auth status.
const ContextAPIKeyAuth = constvars.CONTEXT_API_KEY_AUTH

func (m *Middlewares) APIKeyAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiKey := r.Header.Get(HeaderAPIKey)

		if apiKey == "" {
			next.ServeHTTP(w, r)
			return
		}

		key := m.apiKeyLimitKey(r)
		if m.apiKeyBlocked(key) {
			writeAPIKeyBlocked(w)
			return
		}

		if !validAPIKey(apiKey, m.InternalConfig.App.SuperadminAPIKey) {
			m.recordAPIKeyFailure(w, r, key)
			m.rejectAPIKey(r, w, "Invalid API key provided", exceptions.ErrInvalidAPIKey(nil))
			return
		}

		ctx := context.WithValue(r.Context(), ContextAPIKeyAuth, true)
		ctx = context.WithValue(ctx, keyRoles, []string{constvars.KonsulinRoleSuperadmin})
		ctx = context.WithValue(ctx, keyUID, "api-key-superadmin")

		ctx = context.WithValue(ctx, constvars.CONTEXT_FHIR_ROLE, []string{constvars.KonsulinRoleSuperadmin})
		ctx = context.WithValue(ctx, constvars.CONTEXT_UID, "api-key-superadmin")

		m.Log.Info("API Key authentication successful",
			zap.String("ip", r.RemoteAddr),
			zap.String("endpoint", r.URL.Path),
			zap.String("method", r.Method),
			zap.String("user_agent", r.UserAgent()))

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (m *Middlewares) RequireSuperadminAPIKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiKey := r.Header.Get(HeaderAPIKey)

		if apiKey == "" {
			m.rejectAPIKey(r, w, "Superadmin API key required but not provided", exceptions.ErrAPIKeyRequired(nil))
			return
		}

		key := m.apiKeyLimitKey(r)
		if m.apiKeyBlocked(key) {
			writeAPIKeyBlocked(w)
			return
		}

		if !validAPIKey(apiKey, m.InternalConfig.App.SuperadminAPIKey) {
			m.recordAPIKeyFailure(w, r, key)
			m.rejectAPIKey(r, w, "Invalid superadmin API key provided", exceptions.ErrInvalidAPIKey(nil))
			return
		}

		ctx := context.WithValue(r.Context(), ContextAPIKeyAuth, true)
		ctx = context.WithValue(ctx, keyRoles, []string{constvars.KonsulinRoleSuperadmin})
		ctx = context.WithValue(ctx, keyUID, "api-key-superadmin")
		// Add new typed context keys alongside existing ones
		ctx = context.WithValue(ctx, constvars.CONTEXT_FHIR_ROLE, []string{constvars.KonsulinRoleSuperadmin})
		ctx = context.WithValue(ctx, constvars.CONTEXT_UID, "api-key-superadmin")

		m.Log.Info("Superadmin API key authentication successful",
			zap.String("ip", r.RemoteAddr),
			zap.String("endpoint", r.URL.Path),
			zap.String("method", r.Method),
			zap.String("user_agent", r.UserAgent()))

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
