package middlewares

import (
	"net/http"
	"net/netip"
	"time"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"

	"github.com/go-chi/httprate"
)

// ConditionalRateLimit applies different rate limits based on authentication method
func (m *Middlewares) ConditionalRateLimit(normalLimiter, apiKeyLimiter func(next http.Handler) http.Handler) func(next http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if apiKeyAuth, ok := r.Context().Value(ContextAPIKeyAuth).(bool); ok && apiKeyAuth {
				apiKeyLimiter(next).ServeHTTP(w, r)
			} else {
				normalLimiter(next).ServeHTTP(w, r)
			}
		})
	}
}

// canonicalClientIP resolves the real client IP (honouring trusted proxies) and
// canonicalises it: IPv4 unchanged, IPv6 masked to its /64 network.
func canonicalClientIP(r *http.Request, trusted []netip.Prefix) string {
	return httprate.CanonicalizeIP(resolveClientIP(r, trusted))
}

// clientIPKey returns a rate-limit key based solely on the canonical client IP.
// It is used for API-key traffic, which has no user identity.
func clientIPKey(trusted []netip.Prefix) httprate.KeyFunc {
	return func(r *http.Request) (string, error) {
		return canonicalClientIP(r, trusted), nil
	}
}

// normalKey returns a rate-limit key that prefers the authenticated user id
// ("user:<uid>") and falls back to the canonical client IP ("ip:<ip>") when the
// context holds no real user (missing, empty or the anonymous guest marker).
func normalKey(trusted []netip.Prefix) httprate.KeyFunc {
	return func(r *http.Request) (string, error) {
		if uid, ok := r.Context().Value(constvars.CONTEXT_UID).(string); ok && uid != "" && uid != "anonymous" {
			return "user:" + uid, nil
		}
		return "ip:" + canonicalClientIP(r, trusted), nil
	}
}

// CreateRateLimiters creates the rate limiters for normal and API key requests
func (m *Middlewares) CreateRateLimiters() (normalLimiter, apiKeyLimiter func(next http.Handler) http.Handler) {
	appConfig := m.InternalConfig.App
	trusted := appConfig.TrustedProxies
	normalLimiter = httprate.LimitBy(appConfig.MaxRequests, time.Second, normalKey(trusted))
	apiKeyLimiter = httprate.LimitBy(appConfig.SuperadminAPIKeyRateLimit, time.Second, clientIPKey(trusted))
	return normalLimiter, apiKeyLimiter
}
