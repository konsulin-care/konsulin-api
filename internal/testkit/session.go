// Package testkit provides test doubles for the Konsulin API test suites:
// fake SuperTokens sessions, gateway clients, magic-link senders and the
// helpers that wire them into the real router. Production code must never
// import this package (depguard enforces it).
package testkit

import (
	"net/http"
	"sync"

	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/middlewares"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"

	"github.com/supertokens/supertokens-golang/recipe/session/sessmodels"
)

// IdentityHeader is the test-only request header carrying a registered
// identity name. A request without it resolves to no session, so the
// middlewares take their anonymous fallback path.
const IdentityHeader = "X-Test-Identity"

// Identity is one registered fake session identity.
type Identity struct {
	// UserID is the SuperTokens user id served by GetUserID.
	UserID string
	// Roles are the roles carried in the access token payload.
	Roles []string
	// ActiveRole is the role carried under the active-role payload key
	// (empty means the key is absent).
	ActiveRole string
}

// AuthSession is a SuperTokens session container for tests. It serves the
// configured user id and access token payload and leaves every other
// session-container method unimplemented.
type AuthSession struct {
	sessmodels.SessionContainer

	userID  string
	payload map[string]interface{}
}

// GetUserID returns the configured user id.
func (s *AuthSession) GetUserID() string { return s.userID }

// GetAccessTokenPayload returns the configured access token payload.
func (s *AuthSession) GetAccessTokenPayload() map[string]interface{} {
	return s.payload
}

// NewAuthSession builds a session container for one identity, laying the
// roles and the active role out under the constvars payload keys the
// middlewares and controllers read.
// Parameters: id is the identity to materialise.
// Returns: the session container.
func NewAuthSession(id Identity) sessmodels.SessionContainer {
	roles := make([]interface{}, 0, len(id.Roles))
	for _, role := range id.Roles {
		roles = append(roles, role)
	}
	payload := map[string]interface{}{
		constvars.SupertokenPayloadRolesKey: map[string]interface{}{
			constvars.SupertokenPayloadRolesValueKey: roles,
		},
	}
	if id.ActiveRole != "" {
		payload[constvars.SupertokenPayloadActiveRoleKey] = id.ActiveRole
	}
	return &sessmodels.TypeSessionContainer{
		GetUserID:             func() string { return id.UserID },
		GetAccessTokenPayload: func() map[string]interface{} { return payload },
	}
}

// SessionReader is a middlewares.SessionReader keyed by the test-only
// X-Test-Identity header. A request without a registered identity resolves
// to no session and no error, so callers exercise the anonymous path.
type SessionReader struct {
	mu         sync.RWMutex
	identities map[string]Identity
}

// NewSessionReader builds a reader over the given identity names.
// Parameters: identities maps a header value to the identity it serves.
// Returns: the reader.
func NewSessionReader(identities map[string]Identity) *SessionReader {
	reader := &SessionReader{}
	for name, id := range identities {
		reader.Register(name, id)
	}
	return reader
}

// Register adds or replaces one identity name.
// Parameters: name is the header value, id the identity it serves.
func (r *SessionReader) Register(name string, id Identity) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.identities == nil {
		r.identities = make(map[string]Identity)
	}
	r.identities[name] = id
}

// Lookup resolves one identity name.
// Parameters: name is the header value.
// Returns: the registered identity and whether it exists.
func (r *SessionReader) Lookup(name string) (Identity, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	id, ok := r.identities[name]
	return id, ok
}

// Get resolves the request's identity from the test header. It never calls
// SuperTokens and never writes to the response.
// Parameters: r is the inbound request, w and required are ignored.
// Returns: the registered session container, or nil when the header is
// absent or names an unregistered identity, plus a nil error.
func (r *SessionReader) Get(req *http.Request, _ http.ResponseWriter, _ bool) (sessmodels.SessionContainer, error) {
	name := req.Header.Get(IdentityHeader)
	if name == "" {
		return nil, nil
	}
	id, ok := r.Lookup(name)
	if !ok {
		return nil, nil
	}
	return NewAuthSession(id), nil
}

// Compile-time proof that the fake satisfies the middlewares seam.
var _ middlewares.SessionReader = (*SessionReader)(nil)
