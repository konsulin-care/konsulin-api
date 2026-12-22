// Package api holds scenario and contract tests for the real HTTP stack.
package api

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/apidocs"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/go-chi/chi/v5"
	"go.yaml.in/yaml/v3"
)

// docsDir is the repository-relative OpenCollection contract directory.
const docsDir = "docs/api"

// fhirMount is the chi mount pattern the FHIR proxy is registered on.
const fhirMount = "/fhir/*"

// pathParam matches one chi or OpenCollection path parameter.
var pathParam = regexp.MustCompile(`\{[^}]+\}`)

// runtimeKeys are the top-level request keys that would make a contract file
// executable (scripts, assertions or tests) instead of declarative.
var runtimeKeys = map[string]struct{}{
	"runtime":    {},
	"script":     {},
	"scripts":    {},
	"test":       {},
	"tests":      {},
	"assert":     {},
	"assertions": {},
}

// routeContract is one method and path template registered on the router.
type routeContract struct {
	method string
	path   string
}

// legacyUndocumentedRoutes are registered routes that the current docs/api
// tree does not yet describe. They are grandfathered so the test still fails
// when a new route is added without a contract file; document them and remove
// the entry.
var legacyUndocumentedRoutes = []string{
	routeKey(http.MethodGet, "/health"),
	routeKey(http.MethodPost, "/api/v1/federation/deliveries/{listing}"),
	routeKey(http.MethodPost, "/api/v1/federation/events"),
	routeKey(http.MethodPost, "/api/v1/federation/referrals"),
	routeKey(http.MethodPost, "/api/v1/federation/research/exports"),
	routeKey(http.MethodGet, "/api/v1/federation/research/exports/downloads/{token}"),
	routeKey(http.MethodPost, "/api/v1/hook/interpret"),
	routeKey(http.MethodPost, "/api/v1/referrals"),
	routeKey(http.MethodGet, "/api/v1/referrals/incoming"),
	routeKey(http.MethodPost, "/api/v1/referrals/incoming/{id}/confirm"),
	routeKey(http.MethodPost, "/api/v1/referrals/incoming/{id}/reject"),
	routeKey(http.MethodPost, "/api/v1/research/requests"),
	routeKey(http.MethodGet, "/api/v1/research/requests"),
	routeKey(http.MethodPost, "/api/v1/research/studies/{id}/withdraw"),
	routeKey(http.MethodGet, "/api/v1/services"),
	routeKey(http.MethodGet, "/api/v1/services/requests/{id}"),
	routeKey(http.MethodPost, "/api/v1/services/{provider}/{name}"),
	routeKey(http.MethodPost, "/api/v1/services/{provider}/{name}/sync"),
}

// legacyEmbeddedContracts document routes served outside chi (SuperTokens
// middleware) or removed from the router. They are grandfathered until the
// contract files are updated or deleted.
var legacyEmbeddedContracts = []string{
	routeKey(http.MethodPost, "/api/v1/auth/signout"),
	routeKey(http.MethodPost, "/api/v1/auth/signinup/code/consume"),
	routeKey(http.MethodPost, "/api/v1/callback/service-request"),
}

// legacyDuplicateContracts are superseded request files that still document a
// route already covered by its canonical file. They are grandfathered until
// the duplicate is deleted.
var legacyDuplicateContracts = []string{"switch-active-role.yml"}

// repoRoot resolves the repository root from this test file.
// Parameters: t is the owning test.
// Returns: the absolute repository root path.
func repoRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("contract: cannot resolve source path")
	}
	return filepath.Join(filepath.Dir(thisFile), "..", "..")
}

// walkRoutes collects every route registered on the harness router.
// Parameters: t is the owning test, router the real chi mux.
// Returns: the registered method and path templates.
func walkRoutes(t *testing.T, router *chi.Mux) []routeContract {
	t.Helper()
	var routes []routeContract
	err := chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		routes = append(routes, routeContract{method: method, path: route})
		return nil
	})
	if err != nil {
		t.Fatalf("chi.Walk() error = %v", err)
	}
	return routes
}

// normalizeTemplate canonicalises path parameter names so chi {id} and
// OpenCollection {organizationId} compare equal.
// Parameters: path is a route or contract path template.
// Returns: the path with every parameter replaced by {}.
func normalizeTemplate(path string) string {
	return pathParam.ReplaceAllString(path, "{}")
}

// routeKey builds the method plus normalised path comparison key.
// Parameters: method is the HTTP method, path the path template.
// Returns: the comparison key.
func routeKey(method, path string) string {
	return strings.ToUpper(method) + " " + normalizeTemplate(path)
}

// contains reports whether values includes target.
// Parameters: values is the candidate list, target the sought entry.
// Returns: true when target is present.
func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// isDocumentedRoute reports whether the route belongs to the documented
// server surface (everything under /api/v1 plus /health).
// Parameters: path is the registered route template.
// Returns: true when the route must have exactly one contract file.
func isDocumentedRoute(path string) bool {
	return path == "/health" || path == "/api/v1" || strings.HasPrefix(path, "/api/v1/")
}

// isFHIRContract reports whether a contract documents the FHIR proxy.
// Parameters: path is the normalised contract path.
// Returns: true for the /fhir mount itself and every path below it.
func isFHIRContract(path string) bool {
	return path == "/fhir" || strings.HasPrefix(path, "/fhir/")
}

// isRequestFile reports whether path is an OpenCollection request file rather
// than a folder or collection manifest.
// Parameters: path is the file path.
// Returns: true for YAML request files.
func isRequestFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".yml" && ext != ".yaml" {
		return false
	}
	base := strings.ToLower(filepath.Base(path))
	return base != "folder.yml" && base != "folder.yaml" &&
		base != "opencollection.yml" && base != "opencollection.yaml"
}

// TestRouterRoutesHaveOneContract verifies every registered /api/v1 and
// /health route has exactly one docs/api request file, and every documented
// request maps back to a registered route or the FHIR mount.
func TestRouterRoutesHaveOneContract(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"the registered /api/v1 and /health route surface and the docs/api contract tree describe the same routes",
		"every /api/v1 and /health route has exactly one docs/api request file | every documented request maps back to a registered route or the FHIR mount")

	app := harness.NewApp(t)
	routes := walkRoutes(t, app.Router)
	endpoints, err := apidocs.Load(filepath.Join(repoRoot(t), docsDir))
	if err != nil {
		t.Fatalf("apidocs.Load() error = %v", err)
	}

	byKey := contractsByKey(endpoints)
	registered, hasFHIRMount := registeredRouteSet(routes)
	assertDocumentedRoutesHaveContract(t, routes, byKey)
	assertContractsMatchRoutes(t, endpoints, registered, hasFHIRMount)
}

// contractsByKey indexes contract files by method and normalised path,
// skipping legacy duplicate contracts.
// Parameters: endpoints are the loaded OpenCollection endpoints.
// Returns: the contract files grouped by route key.
func contractsByKey(endpoints []apidocs.Endpoint) map[string][]string {
	byKey := map[string][]string{}
	for _, endpoint := range endpoints {
		if contains(legacyDuplicateContracts, filepath.Base(endpoint.File)) {
			continue
		}
		key := routeKey(endpoint.Method, endpoint.Path)
		byKey[key] = append(byKey[key], endpoint.File)
	}
	return byKey
}

// registeredRouteSet indexes the registered routes and reports whether the
// FHIR mount is present.
// Parameters: routes are the registered router contracts.
// Returns: the route key set and whether /fhir is mounted.
func registeredRouteSet(routes []routeContract) (map[string]struct{}, bool) {
	registered := map[string]struct{}{}
	hasFHIRMount := false
	for _, route := range routes {
		registered[routeKey(route.method, route.path)] = struct{}{}
		if route.path == fhirMount {
			hasFHIRMount = true
		}
	}
	return registered, hasFHIRMount
}

// assertDocumentedRoutesHaveContract asserts every documented route has
// exactly one contract file, allowing grandfathered undocumented routes.
// Parameters: t is the owning test, routes are the registered routes, byKey
// indexes the contract files by route key.
func assertDocumentedRoutesHaveContract(t *testing.T, routes []routeContract, byKey map[string][]string) {
	t.Helper()
	for _, route := range routes {
		if !isDocumentedRoute(route.path) {
			continue
		}
		key := routeKey(route.method, route.path)
		files := byKey[key]
		if len(files) == 0 && contains(legacyUndocumentedRoutes, key) {
			continue
		}
		if len(files) != 1 {
			t.Errorf("route %s %s has %d contract files, want exactly 1 (files: %v)",
				route.method, route.path, len(files), files)
		}
	}
}

// assertContractsMatchRoutes asserts every documented request maps back to a
// registered route, the FHIR mount or a grandfathered embedded route.
// Parameters: t is the owning test, endpoints are the loaded contracts,
// registered is the registered route set, hasFHIRMount reports the FHIR mount.
func assertContractsMatchRoutes(t *testing.T, endpoints []apidocs.Endpoint, registered map[string]struct{}, hasFHIRMount bool) {
	t.Helper()
	for _, endpoint := range endpoints {
		if isFHIRContract(endpoint.Path) {
			if !hasFHIRMount {
				t.Errorf("contract %s documents %s %s but the router has no /fhir mount",
					endpoint.File, endpoint.Method, endpoint.Path)
			}
			continue
		}
		key := routeKey(endpoint.Method, endpoint.Path)
		if _, ok := registered[key]; ok {
			continue
		}
		if contains(legacyEmbeddedContracts, key) {
			continue
		}
		t.Errorf("contract %s documents %s %s but no such route is registered",
			endpoint.File, endpoint.Method, endpoint.Path)
	}
}

// TestContractsDeclareNoRuntime verifies no docs/api request file declares
// runtime scripts, assertions or tests.
func TestContractsDeclareNoRuntime(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"the docs/api contract tree is declarative",
		"no docs/api request file declares runtime scripts, assertions or tests")

	root := filepath.Join(repoRoot(t), docsDir)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !isRequestFile(path) {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		var doc map[string]any
		if parseErr := yaml.Unmarshal(data, &doc); parseErr != nil {
			return parseErr
		}
		for key := range doc {
			if _, forbidden := runtimeKeys[strings.ToLower(strings.TrimSpace(key))]; forbidden {
				t.Errorf("contract %s declares runtime key %q", path, key)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}
