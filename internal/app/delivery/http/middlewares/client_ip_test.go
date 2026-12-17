package middlewares

import (
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mustPrefixes parses CIDR literals for table-driven trust configuration.
func mustPrefixes(t *testing.T, cidrs ...string) []netip.Prefix {
	t.Helper()
	prefixes := make([]netip.Prefix, 0, len(cidrs))
	for _, cidr := range cidrs {
		prefix, err := netip.ParsePrefix(cidr)
		require.NoError(t, err)
		prefixes = append(prefixes, prefix)
	}
	return prefixes
}

// TestResolveClientIP covers peer trust, XFF walking and fail-closed fallbacks.
func TestResolveClientIP(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		xff        []string
		xRealIP    string
		trusted    []netip.Prefix
		want       string
	}{
		{
			name:       "no trusted proxies ignores spoofed XFF",
			remoteAddr: "203.0.113.5:4000",
			xff:        []string{"1.2.3.4"},
			xRealIP:    "5.6.7.8",
			trusted:    nil,
			want:       "203.0.113.5",
		},
		{
			name:       "peer outside trusted prefixes ignores spoofed XFF",
			remoteAddr: "203.0.113.5:4000",
			xff:        []string{"1.2.3.4"},
			xRealIP:    "5.6.7.8",
			trusted:    mustPrefixes(t, "10.0.0.0/8"),
			want:       "203.0.113.5",
		},
		{
			name:       "trusted peer returns rightmost untrusted XFF entry",
			remoteAddr: "10.0.0.2:4000",
			xff:        []string{"198.51.100.7"},
			trusted:    mustPrefixes(t, "10.0.0.0/8"),
			want:       "198.51.100.7",
		},
		{
			name:       "ipv4-mapped trusted peer is unmapped before matching",
			remoteAddr: "[::ffff:10.0.0.2]:4000",
			xff:        []string{"198.51.100.7"},
			trusted:    mustPrefixes(t, "10.0.0.0/8"),
			want:       "198.51.100.7",
		},
		{
			name:       "two XFF header lines are merged then walked right-to-left",
			remoteAddr: "10.0.0.2:4000",
			xff:        []string{"198.51.100.7", "10.1.1.1, 203.0.113.9"},
			trusted:    mustPrefixes(t, "10.0.0.0/8"),
			want:       "203.0.113.9",
		},
		{
			name:       "trusted hops are skipped right-to-left",
			remoteAddr: "10.0.0.2:4000",
			xff:        []string{"198.51.100.7, 10.9.9.9, 10.5.5.5"},
			trusted:    mustPrefixes(t, "10.0.0.0/8"),
			want:       "198.51.100.7",
		},
		{
			name:       "unparseable entry before untrusted IP falls back to peer",
			remoteAddr: "10.0.0.2:4000",
			xff:        []string{"198.51.100.7, garbage"},
			trusted:    mustPrefixes(t, "10.0.0.0/8"),
			want:       "10.0.0.2",
		},
		{
			name:       "XFF made only of trusted hops falls back to peer",
			remoteAddr: "10.0.0.2:4000",
			xff:        []string{"10.1.1.1, 10.2.2.2"},
			trusted:    mustPrefixes(t, "10.0.0.0/8"),
			want:       "10.0.0.2",
		},
		{
			name:       "missing XFF header falls back to peer",
			remoteAddr: "10.0.0.2:4000",
			xRealIP:    "5.6.7.8",
			trusted:    mustPrefixes(t, "10.0.0.0/8"),
			want:       "10.0.0.2",
		},
		{
			name:       "zone on trusted peer is stripped",
			remoteAddr: "[fe80::1%eth0]:4000",
			xff:        []string{"198.51.100.7"},
			trusted:    mustPrefixes(t, "fe80::/10"),
			want:       "198.51.100.7",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "http://example.com/", nil)
			r.RemoteAddr = tt.remoteAddr
			for _, line := range tt.xff {
				r.Header.Add("X-Forwarded-For", line)
			}
			if tt.xRealIP != "" {
				r.Header.Set("X-Real-IP", tt.xRealIP)
			}
			assert.Equal(t, tt.want, resolveClientIP(r, tt.trusted))
		})
	}
}
