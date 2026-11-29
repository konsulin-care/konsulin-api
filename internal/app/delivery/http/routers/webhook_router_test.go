package routers

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/config"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/controllers"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/middlewares"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/supertokens/supertokens-golang/recipe/passwordless"
	"github.com/supertokens/supertokens-golang/recipe/passwordless/plessmodels"
	"github.com/supertokens/supertokens-golang/recipe/session"
	"github.com/supertokens/supertokens-golang/supertokens"
	"go.uber.org/zap"
)

// webhookTestSupertokensOnce guards the one-time supertokens.Init call the
// router setup needs before GetAllCORSHeaders can run.
var webhookTestSupertokensOnce sync.Once

// initWebhookTestSupertokens initializes the supertokens SDK once for the
// webhook router tests. Parameters: none. Returns nothing; never panics.
func initWebhookTestSupertokens() {
	webhookTestSupertokensOnce.Do(func() {
		_ = supertokens.Init(supertokens.TypeInput{
			AppInfo: supertokens.AppInfo{
				AppName:       "konsulin-webhook-router-test",
				APIDomain:     "http://localhost:3001",
				WebsiteDomain: "http://localhost:3000",
			},
			Supertokens: &supertokens.ConnectionInfo{ConnectionURI: "http://localhost:3567"},
			RecipeList: []supertokens.Recipe{
				passwordless.Init(plessmodels.TypeInput{
					FlowType:           "MAGIC_LINK",
					ContactMethodEmail: plessmodels.ContactMethodEmailConfig{Enabled: true},
				}),
				session.Init(nil),
			},
		})
	})
}

// newWebhookTestServices builds a minimal ServicesController for router
// registration only (handlers never run in these tests).
// Parameters: cfg is the router configuration to attach.
// Returns: the controller ready to pass through Controllers.Services.
func newWebhookTestServices(cfg *config.InternalConfig) *controllers.ServicesController {
	return controllers.NewServicesController(zap.NewNop(), nil, nil, nil, nil, nil,
		config.AppGateway{}, cfg)
}

// buildWebhookTestRouter wires a fresh mux through SetupRoutes.
// Parameters: ctrls is the controller bundle to mount.
// Returns: the configured router.
func buildWebhookTestRouter(ctrls Controllers) *chi.Mux {
	initWebhookTestSupertokens()
	cfg := setupRoutesTestConfig()
	mw := &middlewares.Middlewares{Log: zap.NewNop(), InternalConfig: cfg}
	router := chi.NewRouter()
	SetupRoutes(router, cfg, zap.NewNop(), mw, ctrls)
	return router
}

// walkWebhookTestRoutes collects the registered routes as "METHOD path".
// Parameters: t is the owning test; router exposes the registered routes.
// Returns: the set of registered method/path pairs.
func walkWebhookTestRoutes(t *testing.T, router chi.Routes) map[string]bool {
	t.Helper()
	got := map[string]bool{}
	err := chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		got[method+" "+route] = true
		return nil
	})
	require.NoError(t, err)
	return got
}

// TestWebhookRouterBindsAliasesToProvidedController asserts that a router
// built with Controllers.Services set registers the temporary /hook aliases
// and the service-request result route.
func TestWebhookRouterBindsAliasesToProvidedController(t *testing.T) {
	initWebhookTestSupertokens()
	cfg := setupRoutesTestConfig()
	router := buildWebhookTestRouter(Controllers{Services: newWebhookTestServices(cfg)})
	got := walkWebhookTestRoutes(t, router)

	for _, want := range []string{
		"POST /api/v1/hook/interpret",
		"POST /api/v1/hook/synchronous/{service}",
		"POST /api/v1/hook/{service}",
		"GET /api/v1/service-request/{id}/result",
	} {
		assert.True(t, got[want], "expected route %q to be registered", want)
	}
}

// TestWebhookRouterSkipsAliasesWithoutController asserts that a nil
// Controllers.Services leaves the alias routes unregistered even after
// NewServicesController ran elsewhere in the process: the process-wide
// registry is gone, so construction must not leak into router setup.
func TestWebhookRouterSkipsAliasesWithoutController(t *testing.T) {
	initWebhookTestSupertokens()
	cfg := setupRoutesTestConfig()
	// Construct a controller elsewhere, simulating another app's bootstrap.
	_ = newWebhookTestServices(cfg)

	router := buildWebhookTestRouter(Controllers{})
	got := walkWebhookTestRoutes(t, router)

	assert.True(t, got["GET /health"], "sanity: the router was built")
	for route := range got {
		assert.False(t, strings.Contains(route, "/hook"),
			"unexpected hook route %q", route)
		assert.False(t, strings.Contains(route, "/service-request"),
			"unexpected service-request route %q", route)
	}
}

// TestWebhookRouterConcurrentSetupRoutes exercises parallel SetupRoutes calls,
// each with its own ServicesController and mux. Under -race this proves the
// router setup no longer writes shared controller state across apps.
func TestWebhookRouterConcurrentSetupRoutes(t *testing.T) {
	initWebhookTestSupertokens()

	const workers = 8
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			cfg := setupRoutesTestConfig()
			mw := &middlewares.Middlewares{Log: zap.NewNop(), InternalConfig: cfg}
			ctrl := newWebhookTestServices(cfg)
			router := chi.NewRouter()
			SetupRoutes(router, cfg, zap.NewNop(), mw, Controllers{Services: ctrl})
			got := map[string]bool{}
			err := chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
				got[method+" "+route] = true
				return nil
			})
			assert.NoError(t, err)
			assert.True(t, got["POST /api/v1/hook/interpret"])
		}()
	}
	wg.Wait()
}
