package config

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestParseTrustedProxies_Valid verifies CIDRs and bare IPs parse into masked
// prefixes, with bare IPs expanded to full-length prefixes.
func TestParseTrustedProxies_Valid(t *testing.T) {
	prefixes, err := parseTrustedProxies(" 10.0.0.0/8 , 192.168.1.5 ,::1, 2001:db8::1 , fd00::/8 ")
	require.NoError(t, err)
	require.Len(t, prefixes, 5)
	assert.Equal(t, netip.MustParsePrefix("10.0.0.0/8"), prefixes[0])
	assert.Equal(t, netip.MustParsePrefix("192.168.1.5/32"), prefixes[1])
	assert.Equal(t, netip.MustParsePrefix("::1/128"), prefixes[2])
	assert.Equal(t, netip.MustParsePrefix("2001:db8::1/128"), prefixes[3])
	assert.Equal(t, netip.MustParsePrefix("fd00::/8"), prefixes[4])
}

// TestParseTrustedProxies_Masks verifies host bits are cleared from CIDRs.
func TestParseTrustedProxies_Masks(t *testing.T) {
	prefixes, err := parseTrustedProxies("10.1.2.3/8")
	require.NoError(t, err)
	require.Len(t, prefixes, 1)
	assert.Equal(t, netip.MustParsePrefix("10.0.0.0/8"), prefixes[0])
}

// TestParseTrustedProxies_Invalid verifies invalid entries fail with an error
// naming the env var and the offending item.
func TestParseTrustedProxies_Invalid(t *testing.T) {
	for _, raw := range []string{"10.0.0.0/33", "not-an-ip", "10.0.0.0/8,bogus"} {
		prefixes, err := parseTrustedProxies(raw)
		require.Error(t, err)
		assert.Nil(t, prefixes)
		assert.Contains(t, err.Error(), "APP_TRUSTED_PROXIES")
	}
	_, err := parseTrustedProxies("10.0.0.0/33")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "10.0.0.0/33")
	_, err = parseTrustedProxies("not-an-ip")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not-an-ip")
}

// TestParseTrustedProxies_Empty verifies empty and delimiter-only input yields
// an empty list and no error.
func TestParseTrustedProxies_Empty(t *testing.T) {
	for _, raw := range []string{"", "   ", ",", " , , "} {
		prefixes, err := parseTrustedProxies(raw)
		require.NoError(t, err)
		assert.Empty(t, prefixes)
	}
}
