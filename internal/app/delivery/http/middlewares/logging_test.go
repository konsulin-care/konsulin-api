package middlewares

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/config"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// newObservedMiddlewares builds a Middlewares value with trusted proxies and an
// observed logger so log entries can be asserted field by field.
func newObservedMiddlewares(trusted []netip.Prefix) (*Middlewares, *observer.ObservedLogs) {
	core, logs := observer.New(zap.InfoLevel)
	m := &Middlewares{
		Log: zap.New(core),
		InternalConfig: &config.InternalConfig{
			App: config.App{TrustedProxies: trusted},
		},
	}
	return m, logs
}

// fieldsByMessage returns the first entry context for a given log message.
func fieldsByMessage(t *testing.T, logs *observer.ObservedLogs, message string) map[string]interface{} {
	t.Helper()
	for _, entry := range logs.All() {
		if entry.Message == message {
			return entry.ContextMap()
		}
	}
	require.FailNow(t, "log message not found", message)
	return nil
}

// TestLogging_ClientIP verifies both request log entries carry client_ip from
// the trusted X-Forwarded-For chain while remote_addr keeps the raw peer value.
func TestLogging_ClientIP(t *testing.T) {
	m, logs := newObservedMiddlewares(mustPrefixes(t, "10.0.0.0/8"))

	handler := m.Logging(m.Log)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.RemoteAddr = "10.0.0.2:4000"
	req.Header.Set("X-Forwarded-For", "198.51.100.7")
	handler.ServeHTTP(httptest.NewRecorder(), req)

	require.Equal(t, 2, logs.Len())

	started := fieldsByMessage(t, logs, "API request started")
	assert.Equal(t, "198.51.100.7", started[constvars.LoggingClientIPKey])
	assert.Equal(t, "10.0.0.2:4000", started[constvars.LoggingRemoteAddrKey])

	completed := fieldsByMessage(t, logs, "API request completed")
	assert.Equal(t, "198.51.100.7", completed[constvars.LoggingClientIPKey])
	assert.Equal(t, "10.0.0.2:4000", completed[constvars.LoggingRemoteAddrKey])
}

// TestLogging_ClientIPWithoutTrustedProxies verifies client_ip falls back to the
// peer IP when no trusted proxies are configured.
func TestLogging_ClientIPWithoutTrustedProxies(t *testing.T) {
	m := &Middlewares{Log: zap.NewNop()}
	core, logs := observer.New(zap.InfoLevel)
	m.Log = zap.New(core)

	handler := m.Logging(m.Log)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.RemoteAddr = "203.0.113.5:4000"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	handler.ServeHTTP(httptest.NewRecorder(), req)

	require.Equal(t, 2, logs.Len())
	started := fieldsByMessage(t, logs, "API request started")
	assert.Equal(t, "203.0.113.5", started[constvars.LoggingClientIPKey])
	assert.Equal(t, "203.0.113.5:4000", started[constvars.LoggingRemoteAddrKey])
}
