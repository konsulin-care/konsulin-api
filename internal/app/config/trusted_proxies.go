package config

import (
	"fmt"
	"net/netip"
	"strings"
)

// parseTrustedProxies parses APP_TRUSTED_PROXIES: a comma-separated list of
// CIDR prefixes or bare IP addresses. Bare IPv4 addresses become /32 prefixes
// and bare IPv6 addresses become /128 prefixes; entries are trimmed, empty
// entries are skipped, and stored prefixes are masked to their network address.
//
// Parameters:
//   - raw: the raw env var value.
//
// Returns the parsed prefixes. An invalid entry returns an error naming
// APP_TRUSTED_PROXIES and the offending item.
func parseTrustedProxies(raw string) ([]netip.Prefix, error) {
	prefixes := make([]netip.Prefix, 0)
	for _, item := range strings.Split(raw, ",") {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(trimmed)
		if err != nil {
			addr, addrErr := netip.ParseAddr(trimmed)
			if addrErr != nil {
				return nil, fmt.Errorf("env var APP_TRUSTED_PROXIES has invalid entry %q: expected CIDR or IP address", trimmed)
			}
			unmapped := addr.Unmap()
			prefix = netip.PrefixFrom(unmapped, unmapped.BitLen())
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	return prefixes, nil
}
