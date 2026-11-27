package middlewares

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// peerAddr extracts and normalises the TCP peer address from r.RemoteAddr.
// The port is stripped when present (raw value kept otherwise), IPv4-mapped
// IPv6 addresses are unmapped and any zone suffix is dropped. ok is false
// when the peer is not a parseable IP address.
func peerAddr(r *http.Request) (netip.Addr, string, bool) {
	raw := r.RemoteAddr
	host, _, err := net.SplitHostPort(raw)
	if err != nil {
		host = raw
	}
	host = strings.TrimSpace(host)
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, host, false
	}
	return normaliseAddr(addr), host, true
}

// normaliseAddr unmaps IPv4-mapped IPv6 addresses and strips any zone.
func normaliseAddr(addr netip.Addr) netip.Addr {
	return addr.Unmap().WithZone("")
}

// isTrusted reports whether addr falls inside any of the trusted prefixes.
func isTrusted(addr netip.Addr, trusted []netip.Prefix) bool {
	for _, prefix := range trusted {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// forwardedForValues merges every X-Forwarded-For header line in order,
// splitting each on commas and dropping empty entries.
func forwardedForValues(r *http.Request) []string {
	lines := r.Header.Values("X-Forwarded-For")
	if len(lines) == 0 {
		lines = r.Header["X-Forwarded-For"]
	}
	entries := make([]string, 0, len(lines))
	for _, line := range lines {
		for _, part := range strings.Split(line, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			entries = append(entries, part)
		}
	}
	return entries
}

// resolveClientIP returns the real client IP for rate limiting and logging.
//
// The TCP peer from r.RemoteAddr is authoritative unless it sits inside one of
// the trusted prefixes. For a trusted peer the merged X-Forwarded-For chain is
// walked right-to-left, skipping trusted hops; the first untrusted valid entry
// wins. An unparseable entry stops the walk (fail-closed) and the peer is
// returned, as it is when no untrusted hop or no header exists. X-Real-IP is
// never consulted. The returned string is the plain IP, not canonicalised.
func resolveClientIP(r *http.Request, trusted []netip.Prefix) string {
	peer, rawPeer, ok := peerAddr(r)
	if !ok {
		return rawPeer
	}
	if !isTrusted(peer, trusted) {
		return peer.String()
	}
	entries := forwardedForValues(r)
	for i := len(entries) - 1; i >= 0; i-- {
		addr, err := netip.ParseAddr(entries[i])
		if err != nil {
			return peer.String()
		}
		addr = normaliseAddr(addr)
		if isTrusted(addr, trusted) {
			continue
		}
		return addr.String()
	}
	return peer.String()
}
