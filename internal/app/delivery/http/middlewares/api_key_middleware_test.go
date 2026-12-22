package middlewares

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/config"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// apiKeyFailureTestKey is the configured superadmin key used by the failure
// limiter tests.
const apiKeyFailureTestKey = "test-superadmin-api-key-12345"

// newAPIKeyFailureMiddlewares returns a fresh Middlewares and its observer log
// core so limiter state cannot leak between tests.
func newAPIKeyFailureMiddlewares() (*Middlewares, *observer.ObservedLogs) {
	core, logs := observer.New(zap.WarnLevel)
	return &Middlewares{
		Log: zap.New(core),
		InternalConfig: &config.InternalConfig{
			App: config.App{SuperadminAPIKey: apiKeyFailureTestKey},
		},
	}, logs
}

// apiKeyMiddlewares lists the middlewares that share the failure limiter.
func apiKeyMiddlewares() map[string]func(*Middlewares, http.Handler) http.Handler {
	return map[string]func(*Middlewares, http.Handler) http.Handler{
		"APIKeyAuth": func(m *Middlewares, next http.Handler) http.Handler {
			return m.APIKeyAuth(next)
		},
		"RequireSuperadminAPIKey": func(m *Middlewares, next http.Handler) http.Handler {
			return m.RequireSuperadminAPIKey(next)
		},
	}
}

// attemptAPIKey runs one request through mw with the given key and client IP.
func attemptAPIKey(mw func(*Middlewares, http.Handler) http.Handler, m *Middlewares, remoteAddr, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magiclink", nil)
	req.RemoteAddr = remoteAddr
	if key != "" {
		req.Header.Set(HeaderAPIKey, key)
	}
	handler := mw(m, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func TestAPIKeyFailureLimiter_BlocksAfterTenFailures(t *testing.T) {
	for name, mw := range apiKeyMiddlewares() {
		t.Run(name, func(t *testing.T) {
			m, _ := newAPIKeyFailureMiddlewares()
			const client = "203.0.113.10:1234"

			for i := 0; i < apiKeyMaxFailures; i++ {
				rr := attemptAPIKey(mw, m, client, "invalid-api-key")
				assert.Equal(t, http.StatusUnauthorized, rr.Code, "failure %d should be rejected", i+1)
			}

			rr := attemptAPIKey(mw, m, client, apiKeyFailureTestKey)
			assert.Equal(t, http.StatusTooManyRequests, rr.Code, "valid key must be blocked once the budget is spent")
			assert.Equal(t, retryAfterSeconds, rr.Header().Get("Retry-After"))
		})
	}
}

func TestAPIKeyFailureLimiter_ScopesByClientIP(t *testing.T) {
	for name, mw := range apiKeyMiddlewares() {
		t.Run(name, func(t *testing.T) {
			m, _ := newAPIKeyFailureMiddlewares()
			const blockedClient = "203.0.113.10:1234"
			const otherClient = "198.51.100.20:5678"

			for i := 0; i < apiKeyMaxFailures; i++ {
				attemptAPIKey(mw, m, blockedClient, "invalid-api-key")
			}

			rr := attemptAPIKey(mw, m, otherClient, apiKeyFailureTestKey)
			assert.Equal(t, http.StatusOK, rr.Code, "a different client IP must not be blocked")
		})
	}
}

func TestAPIKeyFailureLimiter_ValidKeyNotCounted(t *testing.T) {
	for name, mw := range apiKeyMiddlewares() {
		t.Run(name, func(t *testing.T) {
			m, _ := newAPIKeyFailureMiddlewares()
			const client = "203.0.113.10:1234"

			for i := 0; i < apiKeyMaxFailures-1; i++ {
				attemptAPIKey(mw, m, client, "invalid-api-key")
			}

			for i := 0; i < 5; i++ {
				rr := attemptAPIKey(mw, m, client, apiKeyFailureTestKey)
				assert.Equal(t, http.StatusOK, rr.Code, "successful request %d must pass", i+1)
			}

			rr := attemptAPIKey(mw, m, client, "invalid-api-key")
			assert.Equal(t, http.StatusUnauthorized, rr.Code, "tenth failure is still rejected")

			rr = attemptAPIKey(mw, m, client, apiKeyFailureTestKey)
			assert.Equal(t, http.StatusTooManyRequests, rr.Code, "only failures count towards the budget")
		})
	}
}

func TestAPIKeyFailureLimiter_LogsClientIPAndRemoteAddr(t *testing.T) {
	for name, mw := range apiKeyMiddlewares() {
		t.Run(name, func(t *testing.T) {
			m, logs := newAPIKeyFailureMiddlewares()
			const client = "203.0.113.10:1234"

			rr := attemptAPIKey(mw, m, client, "invalid-api-key")
			assert.Equal(t, http.StatusUnauthorized, rr.Code)

			var found bool
			for _, entry := range logs.All() {
				if entry.Level != zap.WarnLevel {
					continue
				}
				fields := entry.ContextMap()
				if fields[constvars.LoggingClientIPKey] == "203.0.113.10" && fields[constvars.LoggingRemoteAddrKey] == client {
					found = true
				}
			}
			assert.True(t, found, "a warning log must carry client_ip and remote_addr")
		})
	}
}

func TestValidAPIKey(t *testing.T) {
	const key = "test-superadmin-api-key-12345"

	t.Run("Exact match", func(t *testing.T) {
		assert.True(t, validAPIKey(key, key))
	})

	t.Run("Different key", func(t *testing.T) {
		assert.False(t, validAPIKey("some-other-key", key))
	})

	t.Run("Prefix of key", func(t *testing.T) {
		assert.False(t, validAPIKey("test-superadmin", key))
	})

	t.Run("Longer key", func(t *testing.T) {
		assert.False(t, validAPIKey(key+"extra", key))
	})

	t.Run("Empty configured key never matches", func(t *testing.T) {
		assert.False(t, validAPIKey(key, ""))
		assert.False(t, validAPIKey("", ""))
	})
}

func TestEmptyConfiguredAPIKey(t *testing.T) {
	logger := zap.NewNop()
	internalConfig := &config.InternalConfig{
		App: config.App{
			SuperadminAPIKey: "",
		},
	}

	middlewares := &Middlewares{
		Log:            logger,
		InternalConfig: internalConfig,
	}

	const providedKey = "some-non-empty-key"

	t.Run("APIKeyAuth rejects non-empty key", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/api/v1/some-endpoint", nil)
		req.Header.Set(HeaderAPIKey, providedKey)

		handler := middlewares.APIKeyAuth(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
			t.Error("handler should not be called when configured key is empty")
		}))

		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code, "should return 401 Unauthorized for invalid-key error")
	})

	t.Run("RequireSuperadminAPIKey rejects non-empty key", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/api/v1/auth/magiclink", nil)
		req.Header.Set(HeaderAPIKey, providedKey)

		handler := middlewares.RequireSuperadminAPIKey(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
			t.Error("handler should not be called when configured key is empty")
		}))

		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code, "should return 401 Unauthorized for invalid-key error")
	})
}

func TestRequireSuperadminAPIKey(t *testing.T) {
	logger := zap.NewNop()

	testAPIKey := "test-superadmin-api-key-12345"
	internalConfig := &config.InternalConfig{
		App: config.App{
			SuperadminAPIKey: testAPIKey,
		},
	}

	middlewares := &Middlewares{
		Log:            logger,
		InternalConfig: internalConfig,
	}

	testHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiKeyAuth, ok := r.Context().Value(ContextAPIKeyAuth).(bool)
		assert.True(t, ok, "ContextAPIKeyAuth should be set")
		assert.True(t, apiKeyAuth, "ContextAPIKeyAuth should be true")

		roles, ok := r.Context().Value(keyRoles).([]string)
		assert.True(t, ok, "roles should be set in context")
		assert.Len(t, roles, 1, "should have exactly one role")
		assert.Equal(t, constvars.KonsulinRoleSuperadmin, roles[0], "role should be superadmin")

		uid, ok := r.Context().Value(keyUID).(string)
		assert.True(t, ok, "uid should be set in context")
		assert.Equal(t, "api-key-superadmin", uid, "uid should be api-key-superadmin")

		w.WriteHeader(http.StatusOK)
		w.Write([]byte("success"))
	})

	t.Run("Valid API Key", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/api/v1/auth/magiclink", nil)
		req.Header.Set(HeaderAPIKey, testAPIKey)

		rr := httptest.NewRecorder()
		handler := middlewares.RequireSuperadminAPIKey(testHandler)
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusOK, rr.Code, "should return 200 OK for valid API key")
		assert.Equal(t, "success", rr.Body.String(), "should return success message")
	})

	t.Run("Missing API Key", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/api/v1/auth/magiclink", nil)

		rr := httptest.NewRecorder()
		handler := middlewares.RequireSuperadminAPIKey(testHandler)
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code, "should return 401 Unauthorized for missing API key")
	})

	t.Run("Invalid API Key", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/api/v1/auth/magiclink", nil)
		req.Header.Set(HeaderAPIKey, "invalid-api-key")

		rr := httptest.NewRecorder()
		handler := middlewares.RequireSuperadminAPIKey(testHandler)
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code, "should return 401 Unauthorized for invalid API key")
	})

	t.Run("Empty API Key", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/api/v1/auth/magiclink", nil)
		req.Header.Set(HeaderAPIKey, "")

		rr := httptest.NewRecorder()
		handler := middlewares.RequireSuperadminAPIKey(testHandler)
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code, "should return 401 Unauthorized for empty API key")
	})

	t.Run("Case Sensitivity", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/api/v1/auth/magiclink", nil)
		req.Header.Set(HeaderAPIKey, "TEST-SUPERADMIN-API-KEY-12345")

		rr := httptest.NewRecorder()
		handler := middlewares.RequireSuperadminAPIKey(testHandler)
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code, "should return 401 Unauthorized for case-mismatched API key")
	})

	t.Run("Whitespace in API Key", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/api/v1/auth/magiclink", nil)
		req.Header.Set(HeaderAPIKey, " "+testAPIKey+" ")

		rr := httptest.NewRecorder()
		handler := middlewares.RequireSuperadminAPIKey(testHandler)
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code, "should return 401 Unauthorized for API key with whitespace")
	})
}

func TestAPIKeyAuth_Optional(t *testing.T) {
	logger := zap.NewNop()

	testAPIKey := "test-superadmin-api-key-12345"
	internalConfig := &config.InternalConfig{
		App: config.App{
			SuperadminAPIKey: testAPIKey,
		},
	}

	middlewares := &Middlewares{
		Log:            logger,
		InternalConfig: internalConfig,
	}

	t.Run("No API Key - Should Pass", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/api/v1/some-endpoint", nil)

		handler := middlewares.APIKeyAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, ok := r.Context().Value(ContextAPIKeyAuth).(bool)
			assert.False(t, ok, "ContextAPIKeyAuth should not be set when no API key provided")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte("success"))
		}))

		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusOK, rr.Code, "should return 200 OK when no API key provided (optional middleware)")
		assert.Equal(t, "success", rr.Body.String(), "should return success message")
	})

	t.Run("Valid API Key - Should Pass", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/api/v1/some-endpoint", nil)
		req.Header.Set(HeaderAPIKey, testAPIKey)

		handler := middlewares.APIKeyAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			apiKeyAuth, ok := r.Context().Value(ContextAPIKeyAuth).(bool)
			assert.True(t, ok, "ContextAPIKeyAuth should be set")
			assert.True(t, apiKeyAuth, "ContextAPIKeyAuth should be true for valid API key")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte("success"))
		}))

		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusOK, rr.Code, "should return 200 OK for valid API key")
		assert.Equal(t, "success", rr.Body.String(), "should return success message")
	})

	t.Run("Invalid API Key - Should Fail", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/api/v1/some-endpoint", nil)
		req.Header.Set(HeaderAPIKey, "invalid-api-key")

		handler := middlewares.APIKeyAuth(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
			t.Error("handler should not be called for invalid API key")
		}))

		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code, "should return 401 Unauthorized for invalid API key")
	})
}

func TestRequireSuperadminAPIKey_Integration(t *testing.T) {
	logger := zap.NewNop()

	testAPIKey := "test-superadmin-api-key-12345"
	internalConfig := &config.InternalConfig{
		App: config.App{
			SuperadminAPIKey: testAPIKey,
		},
	}

	middlewares := &Middlewares{
		Log:            logger,
		InternalConfig: internalConfig,
	}

	methods := []string{"GET", "POST", "PUT", "DELETE", "PATCH"}

	for _, method := range methods {
		t.Run("Method_"+method, func(t *testing.T) {
			req := httptest.NewRequest(method, "/api/v1/auth/magiclink", nil)
			req.Header.Set(HeaderAPIKey, testAPIKey)

			rr := httptest.NewRecorder()
			handler := middlewares.RequireSuperadminAPIKey(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write([]byte("success"))
			}))
			handler.ServeHTTP(rr, req)

			assert.Equal(t, http.StatusOK, rr.Code, "should return 200 OK for %s method with valid API key", method)
		})
	}
}

func TestRequireSuperadminAPIKey_ContextValues(t *testing.T) {
	logger := zap.NewNop()

	testAPIKey := "test-superadmin-api-key-12345"
	internalConfig := &config.InternalConfig{
		App: config.App{
			SuperadminAPIKey: testAPIKey,
		},
	}

	middlewares := &Middlewares{
		Log:            logger,
		InternalConfig: internalConfig,
	}

	t.Run("Context Values Set Correctly", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/api/v1/auth/magiclink", nil)
		req.Header.Set(HeaderAPIKey, testAPIKey)

		var capturedContext context.Context
		testHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			capturedContext = r.Context()
			w.WriteHeader(http.StatusOK)
		})

		rr := httptest.NewRecorder()
		handler := middlewares.RequireSuperadminAPIKey(testHandler)
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusOK, rr.Code, "should return 200 OK")

		apiKeyAuth, ok := capturedContext.Value(ContextAPIKeyAuth).(bool)
		assert.True(t, ok, "ContextAPIKeyAuth should be set")
		assert.True(t, apiKeyAuth, "ContextAPIKeyAuth should be true")

		roles, ok := capturedContext.Value(keyRoles).([]string)
		assert.True(t, ok, "roles should be set in context")
		assert.Len(t, roles, 1, "should have exactly one role")
		assert.Equal(t, constvars.KonsulinRoleSuperadmin, roles[0], "role should be superadmin")

		uid, ok := capturedContext.Value(keyUID).(string)
		assert.True(t, ok, "uid should be set in context")
		assert.Equal(t, "api-key-superadmin", uid, "uid should be api-key-superadmin")
	})
}
