package blazefake

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

//go:embed testdata/capability.json
var capabilityJSON []byte

// Option configures strict validation of a Server created by NewStrict.
type Option func(*Server)

// WithLenient disables the strict search validation enabled by default.
func WithLenient() Option {
	return func(s *Server) { stateFor(s).setLenient(true) }
}

// NewStrict starts a fake Blaze server that rejects invalid FHIR searches the
// way a strict Blaze would: unknown search parameters, malformed query strings
// and path-style searches return 400 OperationOutcome. Pass WithLenient to turn
// validation off.
func NewStrict(t testing.TB, opts ...Option) *Server {
	t.Helper()
	s := &Server{t: t, store: NewStore()}
	state := stateFor(s)
	state.mu.Lock()
	state.active = true
	state.mu.Unlock()
	statement, err := loadEmbeddedCapability()
	if err != nil {
		t.Fatalf("blazefake: load capability statement: %v", err)
	}
	state.setCapability(statement)
	for _, opt := range opts {
		opt(s)
	}
	s.httpServer = httptest.NewServer(s.strictHandler(http.HandlerFunc(s.serveHTTP)))
	t.Cleanup(s.httpServer.Close)
	t.Cleanup(func() { strictStates.Delete(s) })
	return s
}

// WithLenient disables strict search validation in place and returns the server.
func (s *Server) WithLenient() *Server {
	stateFor(s).setLenient(true)
	return s
}

type strictState struct {
	mu         sync.Mutex
	active     bool
	lenient    bool
	capability *capability
}

// setLenient toggles lenient mode under the state lock.
func (st *strictState) setLenient(lenient bool) {
	st.mu.Lock()
	st.lenient = lenient
	st.mu.Unlock()
}

// setCapability installs the declared search parameters under the state lock.
func (st *strictState) setCapability(statement *capability) {
	st.mu.Lock()
	st.capability = statement
	st.mu.Unlock()
}

var strictStates sync.Map // map[*Server]*strictState

// stateFor returns the strict state registered for s, creating it if needed.
func stateFor(s *Server) *strictState {
	if existing, ok := strictStates.Load(s); ok {
		return existing.(*strictState)
	}
	actual, _ := strictStates.LoadOrStore(s, &strictState{})
	return actual.(*strictState)
}

// strictHandler validates each request before delegating to next.
func (s *Server) strictHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if diagnostics, invalid := s.strictViolation(r, splitPath(r.URL.Path)); invalid {
			s.writeJSON(w, "", http.StatusBadRequest, invalidOutcome(diagnostics))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// capability holds the search parameters declared by a CapabilityStatement,
// keyed by resource type.
type capability struct {
	searchParams map[string]map[string]bool
}

type capabilityStatement struct {
	ResourceType string           `json:"resourceType"`
	Rest         []capabilityRest `json:"rest"`
}

type capabilityRest struct {
	Mode     string               `json:"mode"`
	Resource []capabilityResource `json:"resource"`
}

type capabilityResource struct {
	Type        string                  `json:"type"`
	SearchParam []capabilitySearchParam `json:"searchParam"`
}

type capabilitySearchParam struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

const paramCount, paramOffset, paramTotal, paramSummary, valueCount = "_count", "_offset", "_total", "_summary", "count"

var (
	embeddedCapabilityOnce sync.Once
	embeddedCapability     *capability
	embeddedCapabilityErr  error
)

// loadEmbeddedCapability parses the embedded real Blaze CapabilityStatement once.
func loadEmbeddedCapability() (*capability, error) {
	embeddedCapabilityOnce.Do(func() {
		embeddedCapability, embeddedCapabilityErr = parseCapability(capabilityJSON)
	})
	return embeddedCapability, embeddedCapabilityErr
}

// parseCapability extracts the declared search parameters per resource type.
func parseCapability(raw []byte) (*capability, error) {
	var statement capabilityStatement
	if err := json.Unmarshal(raw, &statement); err != nil {
		return nil, err
	}
	if statement.ResourceType != "CapabilityStatement" {
		return nil, fmt.Errorf("expected CapabilityStatement, got %q", statement.ResourceType)
	}
	params := collectSearchParams(statement)
	if len(params) == 0 {
		return nil, fmt.Errorf("capability statement declares no resource search parameters")
	}
	return &capability{searchParams: params}, nil
}

func collectSearchParams(statement capabilityStatement) map[string]map[string]bool {
	params := map[string]map[string]bool{}
	for _, rest := range statement.Rest {
		for _, resource := range rest.Resource {
			addResourceSearchParams(params, resource)
		}
	}
	return params
}

// addResourceSearchParams records the declared search parameter names of one resource.
func addResourceSearchParams(params map[string]map[string]bool, resource capabilityResource) {
	if resource.Type == "" {
		return
	}
	declared := params[resource.Type]
	if declared == nil {
		declared = map[string]bool{}
		params[resource.Type] = declared
	}
	for _, param := range resource.SearchParam {
		if param.Name != "" {
			declared[param.Name] = true
		}
	}
}

var resultParams = map[string]bool{
	paramCount: true, "_sort": true, "_elements": true, paramSummary: true,
	"_include": true, "_revinclude": true, paramTotal: true, "_format": true,
	paramOffset: true, "_since": true,
}

// strictViolation reports whether the request must be rejected by strict mode,
// returning the reason to expose in the OperationOutcome diagnostics.
func (s *Server) strictViolation(r *http.Request, seg []string) (string, bool) {
	state := stateFor(s)
	state.mu.Lock()
	active, lenient, statement := state.active, state.lenient, state.capability
	state.mu.Unlock()
	if !active || lenient {
		return "", false
	}
	if len(seg) >= 2 && strings.Contains(seg[1], "=") {
		return fmt.Sprintf("Path-style search `%s` is not supported; use query parameters.", r.URL.Path), true
	}
	if len(seg) != 1 || r.Method != http.MethodGet {
		return "", false
	}
	raw := r.URL.RawQuery
	if strings.HasPrefix(raw, "?") || strings.HasPrefix(raw, "&") || strings.Contains(raw, "&?") {
		return fmt.Sprintf("Malformed query string %q.", raw), true
	}
	if statement == nil {
		return "", false
	}
	declared, known := statement.searchParams[seg[0]]
	if !known {
		return "", false
	}
	return searchParamViolation(r, declared, seg[0])
}

func searchParamViolation(r *http.Request, declared map[string]bool, resourceType string) (string, bool) {
	for key, values := range r.URL.Query() {
		if resultParam(key) {
			if reason, bad := invalidResultParam(key, values); bad {
				return reason, true
			}
			continue
		}
		if declaredSearchParam(declared, key) {
			continue
		}
		return fmt.Sprintf("Search parameter `%s` is not supported for %s.", key, resourceType), true
	}
	return "", false
}

func resultParam(key string) bool {
	if resultParams[key] {
		return true
	}
	if i := strings.Index(key, ":"); i > 0 {
		return resultParams[key[:i]]
	}
	return false
}

func invalidResultParam(key string, values []string) (string, bool) {
	base := key
	if i := strings.Index(base, ":"); i > 0 {
		base = base[:i]
	}
	allowed := map[string]map[string]bool{
		paramSummary: {"true": true, "false": true, "text": true, "data": true, valueCount: true},
		paramTotal:   {"none": true, "estimate": true, "accurate": true},
	}
	if valid, ok := allowed[base]; ok {
		for _, value := range values {
			if !valid[value] {
				return fmt.Sprintf("Search parameter `%s` has invalid value %q.", base, value), true
			}
		}
		return "", false
	}
	if base != paramCount && base != paramOffset {
		return "", false
	}
	for _, value := range values {
		if _, err := strconv.Atoi(value); err != nil {
			return fmt.Sprintf("Search parameter `%s` must be an integer, got %q.", base, value), true
		}
	}
	return "", false
}

func declaredSearchParam(declared map[string]bool, key string) bool {
	if strings.HasPrefix(key, "_has:") {
		return true
	}
	candidates := []string{key}
	unmodified := key
	if i := strings.Index(unmodified, ":"); i > 0 {
		unmodified = unmodified[:i]
		candidates = append(candidates, unmodified)
	}
	if i := strings.Index(key, "."); i > 0 {
		root := key[:i]
		candidates = append(candidates, root)
		if j := strings.Index(root, ":"); j > 0 {
			candidates = append(candidates, root[:j])
		}
	}
	for _, candidate := range candidates {
		if declared[candidate] {
			return true
		}
	}
	return false
}

func invalidOutcome(diagnostics string) map[string]any {
	return map[string]any{
		fieldResourceType: "OperationOutcome",
		"issue": []any{map[string]any{
			"severity": "error", "code": "invalid", "diagnostics": diagnostics,
		}},
	}
}
