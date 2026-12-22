package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/controllers"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/routers"
	servicecore "github.com/konsulin-care/konsulin-api/internal/app/services/core/services"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/konsulin-care/konsulin-api/internal/testkit"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const (
	servicesListPath    = "/api/v1/services"
	servicesInvokePath  = "/api/v1/services/automation/%s"
	servicesSyncPath    = "/api/v1/services/automation/%s/sync"
	servicesRequestPath = "/api/v1/services/requests/%s"
	servicesClinicParty = "party-clinic"
	servicesSyncReply   = `{"summary":"avatar updated"}`
)

// servicesGuestServices are the only automation listings Guest may invoke.
var servicesGuestServices = []string{"interpret", "modify-profile", "update-avatar"}

// servicesDirectory is a contracts.ListingDirectory double serving fixed rows.
type servicesDirectory struct{ listings []contracts.Listing }

// FindListing resolves one listing by provider party and name.
func (d *servicesDirectory) FindListing(_ context.Context, provider, name string) (*contracts.Listing, error) {
	for i := range d.listings {
		if d.listings[i].ProviderPartyID == provider && d.listings[i].Name == name {
			found := d.listings[i]
			return &found, nil
		}
	}
	return nil, contracts.ErrListingNotFound
}

// ListWebhookListings returns every fake listing.
func (d *servicesDirectory) ListWebhookListings(context.Context) ([]contracts.Listing, error) {
	return append([]contracts.Listing(nil), d.listings...), nil
}

// Enlist fails loudly because the scenario never enlists.
func (*servicesDirectory) Enlist(context.Context, contracts.EnlistRequest) (string, error) {
	return "", errors.New("services scenario: enlist is not supported")
}

// servicesRequests is an in-memory ServiceRequest FHIR client double, so the
// async receipt can be read back through the real result usecase.
type servicesRequests struct {
	mu          sync.Mutex
	next, calls int
	byID        map[string]*fhir_dto.GetServiceRequestOutput
}

// CreateServiceRequest stores one receipt and mints its id.
func (c *servicesRequests) CreateServiceRequest(_ context.Context, in *fhir_dto.CreateServiceRequestInput) (*fhir_dto.CreateServiceRequestOutput, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next++
	c.calls++
	id := fmt.Sprintf("sr-%d", c.next)
	stored := &fhir_dto.GetServiceRequestOutput{
		ResourceType: in.ResourceType, ID: id, Status: in.Status, Intent: in.Intent,
		Subject: in.Subject, AuthoredOn: in.AuthoredOn, Note: in.Note,
	}
	if in.Requester != nil {
		stored.Requester = *in.Requester
	}
	c.byID[id] = stored
	return &fhir_dto.CreateServiceRequestOutput{
		ResourceType: in.ResourceType, ID: id, Status: in.Status, Intent: in.Intent,
		Subject: in.Subject, AuthoredOn: in.AuthoredOn, Note: in.Note,
	}, nil
}

// GetServiceRequestByIDAndVersion fails loudly; the scenario reads no history.
func (*servicesRequests) GetServiceRequestByIDAndVersion(context.Context, string, string) (*fhir_dto.GetServiceRequestOutput, error) {
	return nil, errors.New("services scenario: history reads are not supported")
}

// Search serves the receipt for one _id filter.
func (c *servicesRequests) Search(_ context.Context, in *fhir_dto.SearchServiceRequestInput) ([]fhir_dto.GetServiceRequestOutput, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, ok := c.byID[in.ID]
	if !ok {
		return nil, nil
	}
	return []fhir_dto.GetServiceRequestOutput{*stored}, nil
}

// Update applies the receipt's identifier, requester and status changes.
func (c *servicesRequests) Update(_ context.Context, id string, in *fhir_dto.UpdateServiceRequestInput) (*fhir_dto.GetServiceRequestOutput, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, ok := c.byID[id]
	if !ok {
		return nil, fmt.Errorf("services scenario: unknown service request %q", id)
	}
	c.calls++
	stored.Status = in.Status
	stored.Intent = in.Intent
	stored.Subject = in.Subject
	stored.Note = in.Note
	if in.Requester != nil {
		stored.Requester = *in.Requester
	}
	out := *stored
	return &out, nil
}

// EnsureAllNecessaryGroupsExists is a no-op in the double.
func (*servicesRequests) EnsureAllNecessaryGroupsExists(context.Context) error { return nil }

// newServicesApp boots the harness and rebuilds the router over a services
// controller wired to the fake directory, webhook client and receipt store.
// Returns: the ready app and the receipt double.
func newServicesApp(t *testing.T) (*harness.App, *servicesRequests) {
	t.Helper()
	app := harness.NewApp(t)
	directory := &servicesDirectory{listings: servicesListings(app)}
	requests := &servicesRequests{byID: map[string]*fhir_dto.GetServiceRequestOutput{}}
	invoker := servicecore.NewInvoker(app.Webhooks, directory,
		servicecore.NewFHIRServiceRequestRecorder(requests))
	results := servicecore.NewResultUsecase(requests, &app.Config.Gateway, zap.NewNop())
	ctrl := controllers.ServicesControllerDeps{
		Logger:     zap.NewNop(),
		Directory:  directory,
		Resolver:   servicecore.NewProviderResolver(&app.Config.Gateway),
		Invoker:    invoker,
		Results:    results,
		GatewayEnv: app.Config.Gateway,
		Config:     app.Config,
	}.Build()
	router := chi.NewRouter()
	routers.SetupRoutes(router, app.Config, zap.NewNop(), app.Middlewares, routers.Controllers{
		Services: ctrl,
		Gateway:  app.Gateway,
	})
	app.Router = router
	return app, requests
}

// servicesListings builds the fake directory rows: the Guest automation
// services plus a Superadmin-only automation listing.
func servicesListings(app *harness.App) []contracts.Listing {
	automation := app.Config.Gateway.AutomationPartyID
	names := append(append([]string{}, servicesGuestServices...), "send-wa-link")
	listings := make([]contracts.Listing, 0, len(names))
	for _, name := range names {
		listings = append(listings, contracts.Listing{
			ListingID: "listing-" + name, ProviderPartyID: automation, Name: name,
			Description: name + " automation service", Currency: "IDR", Invocation: "webhook",
		})
	}
	return listings
}

// TestServicesDiscoveryAndInvocation asserts the marketplace service routes
// against the real router, middleware chain and Casbin policy: discovery is
// role-filtered, the async invocation enqueues at the provider party and its
// request id reads back, the sync variant returns the opened reply, unknown
// providers and services fail closed, and Guest may invoke only the three
// automation listings the policy grants.
func TestServicesDiscoveryAndInvocation(t *testing.T) {
	t.Parallel()

	harness.Scenario(t,
		"the marketplace service routes run against the real router, middleware chain and Casbin policy: discovery is role-filtered, the async invocation enqueues at the provider party and reads back, the sync variant returns the opened reply, unknown providers and services fail closed, and Guest may invoke only the three permitted automation listings",
		"guest discovery lists exactly the three permitted automation services | async invocation enqueues once at the provider party and its receipt reads back as active with no result | sync invocation returns the opened reply inline | unknown providers and services fail closed with 404 without reaching the gateway | guest may invoke only the permitted automation listings")

	app, requests := newServicesApp(t)
	guest := app.As(constvars.KonsulinRoleGuest)

	t.Run("guest discovery exposes only the permitted automation services", func(t *testing.T) {
		harness.Scenario(t, "guest discovery exposes only the permitted automation services",
			"status is 200 | the listed names are exactly the permitted automation services | every visible provider is the automation alias")
		status, _, body := guest.Do(http.MethodGet, servicesListPath, nil)
		require.Equal(t, http.StatusOK, status, "guest discovery must succeed, body: %v", body)
		names := make([]string, 0, len(servicesGuestServices))
		providers := map[string]bool{}
		for _, row := range servicesRows(t, body) {
			names = append(names, servicesString(t, row, "name"))
			providers[servicesString(t, row, "provider")] = true
		}
		assert.ElementsMatch(t, servicesGuestServices, names,
			"guest discovery must list exactly the permitted automation services")
		assert.Equal(t, map[string]bool{"automation": true}, providers,
			"every guest-visible listing must use the automation alias")
	})

	t.Run("async invocation enqueues at the provider and reads back", func(t *testing.T) {
		harness.Scenario(t, "async invocation enqueues at the provider and reads back",
			"status is 202 | exactly one enqueue targets the provider party under the listing name | the owner reads the receipt back as active with no result | the receipt is created and stamped once")
		app.Webhooks.Reset()
		status, _, body := guest.Do(http.MethodPost,
			fmt.Sprintf(servicesInvokePath, "interpret"), []byte(`{"text":"hello"}`))
		require.Equal(t, http.StatusAccepted, status,
			"an authorized async invocation must be accepted, body: %v", body)
		requestID := servicesString(t, servicesData(t, body), "requestId")

		enqueued := app.Webhooks.CallsOfKind(testkit.WebhookEnqueue)
		require.Len(t, enqueued, 1, "the async invocation must enqueue exactly once")
		assert.Equal(t, app.Config.Gateway.AutomationPartyID, enqueued[0].To,
			"the invocation must target the provider party")
		assert.Equal(t, "interpret", enqueued[0].Service, "the enqueued service must be the listing name")

		status, _, body = guest.Do(http.MethodGet, fmt.Sprintf(servicesRequestPath, requestID), nil)
		require.Equal(t, http.StatusOK, status, "the owner must read the receipt, body: %v", body)
		view := servicesData(t, body)
		assert.Equal(t, "active", view["status"], "a fresh receipt must be active")
		assert.Equal(t, "", view["result"], "a fresh receipt carries no result yet")
		assert.Equal(t, 2, requests.calls, "the receipt must be created and stamped once")
	})

	t.Run("sync invocation returns the opened reply", func(t *testing.T) {
		harness.Scenario(t, "sync invocation returns the opened reply",
			"status is 200 | the opened reply is returned inline | exactly one sync forward is made")
		app.Webhooks.Reset()
		app.Webhooks.SetSyncResult([]byte(servicesSyncReply), nil)
		status, _, body := guest.Do(http.MethodPost,
			fmt.Sprintf(servicesSyncPath, "update-avatar"), []byte(`{"avatar":"a.png"}`))
		require.Equal(t, http.StatusOK, status,
			"an authorized sync invocation must succeed, body: %v", body)
		assert.Equal(t, "avatar updated", servicesData(t, body)["summary"],
			"the opened reply must be returned inline")
		assert.Len(t, app.Webhooks.CallsOfKind(testkit.WebhookSync), 1,
			"the sync invocation must forward exactly once")
	})

	t.Run("unknown provider or service is rejected", func(t *testing.T) {
		harness.Scenario(t, "unknown provider or service is rejected",
			"each unknown or internal path returns 404 with an error envelope | no request reaches the gateway")
		tests := []struct {
			name string
			path string
		}{
			{name: "unknown provider", path: "/api/v1/services/" + servicesClinicParty + "/summarize-note"},
			{name: "unknown service", path: fmt.Sprintf(servicesInvokePath, "unknown-service")},
			{name: "internal listing name", path: "/api/v1/services/send-magiclink/interpret"},
			{name: "unknown sync service", path: fmt.Sprintf(servicesSyncPath, "unknown-service")},
		}
		for _, tt := range tests {
			harness.Scenario(t, tt.name,
				"status is 404 with an error envelope | the request never reaches the gateway")
			app.Webhooks.Reset()
			status, _, body := guest.Do(http.MethodPost, tt.path, []byte(`{}`))
			assert.Equal(t, http.StatusNotFound, status, "%s must be rejected, body: %v", tt.name, body)
			assertErrorEnvelope(t, status, body)
			assert.Empty(t, app.Webhooks.Calls(), "%s must not reach the gateway", tt.name)
		}
	})

	t.Run("guest may invoke only the permitted automation services", func(t *testing.T) {
		harness.Scenario(t, "guest may invoke only the permitted automation services",
			"each permitted automation listing returns 202 | the Superadmin-only listing returns 404 with an error envelope")
		allowed := map[string]bool{}
		for _, name := range servicesGuestServices {
			allowed[name] = true
		}
		for _, name := range append(append([]string{}, servicesGuestServices...), "send-wa-link") {
			criteria := "status is 202 because the guest may invoke the listing"
			if !allowed[name] {
				criteria = "status is 404 with an error envelope because the guest may not invoke the listing"
			}
			harness.Scenario(t, name, criteria)
			app.Webhooks.Reset()
			status, _, body := guest.Do(http.MethodPost, fmt.Sprintf(servicesInvokePath, name), []byte(`{}`))
			if allowed[name] {
				assert.Equal(t, http.StatusAccepted, status,
					"guest must be allowed to invoke %s, body: %v", name, body)
				continue
			}
			assert.Equal(t, http.StatusNotFound, status, "guest must be denied %s, body: %v", name, body)
			assertErrorEnvelope(t, status, body)
		}
	})
}

// servicesRows decodes the discovery envelope into its row objects.
func servicesRows(t *testing.T, body any) []map[string]any {
	t.Helper()
	envelope, ok := body.(map[string]any)
	require.True(t, ok, "response must decode to an envelope, got: %v", body)
	raw, ok := envelope["data"].([]any)
	require.True(t, ok, "discovery data must be a rows array, got: %v", body)
	rows := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		row, ok := item.(map[string]any)
		require.True(t, ok, "each discovery row must be an object, got: %v", item)
		rows = append(rows, row)
	}
	return rows
}

// servicesData decodes the success envelope's data member.
func servicesData(t *testing.T, body any) map[string]any {
	t.Helper()
	envelope, ok := body.(map[string]any)
	require.True(t, ok, "response must decode to an envelope, got: %v", body)
	data, ok := envelope["data"].(map[string]any)
	require.True(t, ok, "success envelope must carry a data object, got: %v", body)
	return data
}

// servicesString reads a required string member off an object.
func servicesString(t *testing.T, row map[string]any, key string) string {
	t.Helper()
	value, ok := row[key].(string)
	require.True(t, ok, "object member %q must be a string, got: %v", key, row)
	return value
}
