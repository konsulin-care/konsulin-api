package harness_test

import (
	"net/http"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/middlewares"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWiredCore asserts that NewApp mounts the real auth, schedule,
// organization and privacy controllers and that a superadmin magic-link
// request runs through the real auth usecase into the capturing sender.
func TestWiredCore(t *testing.T) {
	// Not parallel on purpose: the production usecase and controller
	// constructors are process-wide singletons, so a single App owns every
	// wired dependency for the whole binary. Parallel sibling tests only
	// exercise the middleware chain and are released after this test.
	app := harness.NewApp(t)

	routes := []struct {
		name   string
		method string
		path   string
		body   []byte
	}{
		{name: "schedule", method: http.MethodPost, path: "/api/v1/schedule/unavailable", body: []byte(`{}`)},
		{name: "organization", method: http.MethodPost, path: "/api/v1/organizations/org-1/roles", body: []byte(`{}`)},
		{name: "privacy", method: http.MethodDelete, path: "/api/v1/privacy/purge"},
	}
	for _, tt := range routes {
		status, _, _ := app.As(constvars.KonsulinRolePatient).Do(tt.method, tt.path, tt.body)
		assert.NotEqual(t, http.StatusNotFound, status, "%s %s must be served by a real controller", tt.method, tt.path)
	}

	status, _, body := app.As(constvars.KonsulinRoleGuest).
		WithHeader(middlewares.HeaderAPIKey, app.Config.App.SuperadminAPIKey).
		Do(http.MethodPost, "/api/v1/auth/magiclink", []byte(`{"email":"patient@example.com"}`))

	require.Equal(t, http.StatusOK, status, "body: %v", body)
	inputs := app.Sender.Inputs()
	require.Len(t, inputs, 1)
	assert.Equal(t, "patient@example.com", inputs[0].Email)
	assert.NotEmpty(t, inputs[0].URL)
}
