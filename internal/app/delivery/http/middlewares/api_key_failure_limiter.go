package middlewares

import (
	"math"
	"net/http"
	"time"

	"github.com/go-chi/httprate"
)

// apiKeyMaxFailures is the number of failed API-key attempts allowed per
// client IP within apiKeyFailureWindow.
const apiKeyMaxFailures = 10

// apiKeyFailureWindow is the sliding window for failed API-key attempts.
const apiKeyFailureWindow = time.Minute

// retryAfterSeconds is sent as Retry-After when a client IP is blocked.
const retryAfterSeconds = "60"

// failureLimiter lazily builds the shared failed-attempt limiter. It is lazy so
// that struct-literal Middlewares values (used in tests) work without setup.
func (m *Middlewares) failureLimiter() *httprate.RateLimiter {
	m.apiKeyLimiterOnce.Do(func() {
		m.apiKeyLimiter = httprate.NewRateLimiter(
			apiKeyMaxFailures,
			apiKeyFailureWindow,
			httprate.WithResponseHeaders(httprate.ResponseHeaders{}),
		)
	})
	return m.apiKeyLimiter
}

// apiKeyLimitKey returns the canonical client IP used as the failure key.
func (m *Middlewares) apiKeyLimitKey(r *http.Request) string {
	return httprate.CanonicalizeIP(resolveClientIP(r, m.trustedProxies()))
}

// apiKeyBlocked reports whether key has reached the failed-attempt budget.
func (m *Middlewares) apiKeyBlocked(key string) bool {
	_, rate, _ := m.failureLimiter().Status(key)
	return int(math.Round(rate)) >= apiKeyMaxFailures
}

// recordAPIKeyFailure records one failed API-key attempt for key. Response
// headers are disabled so the limiter does not leak rate-limit metadata.
func (m *Middlewares) recordAPIKeyFailure(w http.ResponseWriter, r *http.Request, key string) {
	m.failureLimiter().OnLimit(w, r, key)
}

// writeAPIKeyBlocked responds with 429 and a Retry-After hint for a blocked IP.
func writeAPIKeyBlocked(w http.ResponseWriter) {
	w.Header().Set("Retry-After", retryAfterSeconds)
	w.WriteHeader(http.StatusTooManyRequests)
}
