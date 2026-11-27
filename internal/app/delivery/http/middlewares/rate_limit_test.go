package middlewares

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/config"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestNormalKey locks the normal-limiter keying contract: a real user id wins,
// while missing, empty or anonymous identities fall back to the canonical IP.
func TestNormalKey(t *testing.T) {
	tests := []struct {
		name       string
		uid        any
		remoteAddr string
		want       string
	}{
		{"real user id", "user-123", "192.168.1.10:53000", "user:user-123"},
		{"missing uid", nil, "192.168.1.10:53000", "ip:192.168.1.10"},
		{"empty uid", "", "192.168.1.10:53000", "ip:192.168.1.10"},
		{"anonymous guest", "anonymous", "192.168.1.10:53000", "ip:192.168.1.10"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "http://example.com/", nil)
			r.RemoteAddr = tt.remoteAddr
			if tt.uid != nil {
				r = r.WithContext(context.WithValue(r.Context(), constvars.CONTEXT_UID, tt.uid))
			}
			got, err := normalKey(nil)(r)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestClientIPKey covers the deprecated remoteAddrKey contract (empty trusted
// list) plus trusted-XFF resolution followed by canonicalisation.
func TestClientIPKey(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		xff        string
		trusted    []netip.Prefix
		want       string
	}{
		{"ipv4 strips port", "192.168.1.10:53000", "", nil, "192.168.1.10"},
		{"ipv6 masked to /64", "[2001:db8:abcd:1234:5678:9abc:def0:1]:53000", "", nil, "2001:db8:abcd:1234::"},
		{"no port falls back to raw", "plain-host", "", nil, "plain-host"},
		{"empty addr stays empty", "", "", nil, ""},
		{"trusted XFF ipv4 unchanged", "10.0.0.2:4000", "198.51.100.7", mustPrefixes(t, "10.0.0.0/8"), "198.51.100.7"},
		{
			name:       "trusted XFF ipv6 masked to /64",
			remoteAddr: "10.0.0.2:4000",
			xff:        "2001:db8:abcd:1234:5678:9abc:def0:1",
			trusted:    mustPrefixes(t, "10.0.0.0/8"),
			want:       "2001:db8:abcd:1234::",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "http://example.com/", nil)
			r.RemoteAddr = tt.remoteAddr
			if tt.xff != "" {
				r.Header.Set("X-Forwarded-For", tt.xff)
			}
			got, err := clientIPKey(tt.trusted)(r)
			if err != nil {
				t.Fatalf("clientIPKey() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("clientIPKey() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestConditionalRateLimit verifies the limiter enforces MaxRequests=1 per key:
// a repeated key is rejected with Retry-After, while other keys pass.
func TestConditionalRateLimit(t *testing.T) {
	mw := &Middlewares{InternalConfig: &config.InternalConfig{
		App: config.App{MaxRequests: 1, SuperadminAPIKeyRateLimit: 1},
	}}
	normalLimiter, apiKeyLimiter := mw.CreateRateLimiters()
	handler := mw.ConditionalRateLimit(normalLimiter, apiKeyLimiter)(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) },
	))

	serve := func(remoteAddr, uid string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://example.com/", nil)
		r.RemoteAddr = remoteAddr
		if uid != "" {
			r = r.WithContext(context.WithValue(r.Context(), constvars.CONTEXT_UID, uid))
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}

	first := serve("192.168.1.10:1000", "")
	require.Equal(t, http.StatusOK, first.Code)

	second := serve("192.168.1.10:1001", "")
	require.Equal(t, http.StatusTooManyRequests, second.Code)
	assert.NotEmpty(t, second.Header().Get("Retry-After"))

	otherIP := serve("192.168.1.11:1000", "")
	assert.Equal(t, http.StatusOK, otherIP.Code)

	otherUserFirst := serve("192.168.1.10:1002", "user-a")
	require.Equal(t, http.StatusOK, otherUserFirst.Code)
	otherUserSecond := serve("192.168.1.10:1003", "user-b")
	assert.Equal(t, http.StatusOK, otherUserSecond.Code)
}
