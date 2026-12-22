package api

import (
	"context"
	"net/http"
	"net/url"
	"sync"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/controllers"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/routers"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/researchers"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const (
	// researchResearchersPath is the collaborating-researcher lookup and invite route.
	researchResearchersPath = "/api/v1/research/researchers"
	// researchResearcherUID is the session uid of the Researcher identity.
	researchResearcherUID = "researcher-user"
	// researchInviteLimit is the invite budget the scenario app enforces per minute.
	researchInviteLimit = 2
)

// fakeResearcherDirectory records lookup and invite calls and returns fixed
// results, so the scenario tests exercise the real router and middleware chain
// without contacting SuperTokens or FHIR.
type fakeResearcherDirectory struct {
	mu       sync.Mutex
	lookups  []string
	invites  []researchers.InviteInput
	lookup   *researchers.LookupResult
	invite   *researchers.InviteResult
	lookupEr error
	inviteEr error
}

// Lookup records the email and returns the configured result.
// Parameters: ctx is ignored, email is the untrusted query value.
// Returns the configured result or error.
func (f *fakeResearcherDirectory) Lookup(_ context.Context, email string) (*researchers.LookupResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups = append(f.lookups, email)
	return f.lookup, f.lookupEr
}

// Invite records the input and returns the configured result.
// Parameters: ctx is ignored, input is the decoded invite body.
// Returns the configured result or error.
func (f *fakeResearcherDirectory) Invite(_ context.Context, input researchers.InviteInput) (*researchers.InviteResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.invites = append(f.invites, input)
	return f.invite, f.inviteEr
}

// recordedLookups returns a copy of the recorded lookup emails.
// Returns the lookup emails in call order.
func (f *fakeResearcherDirectory) recordedLookups() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.lookups...)
}

// recordedInvites returns a copy of the recorded invite inputs.
// Returns the invite inputs in call order.
func (f *fakeResearcherDirectory) recordedInvites() []researchers.InviteInput {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]researchers.InviteInput(nil), f.invites...)
}

// newResearchResearchersApp mounts routers.SetupRoutes over a fake researcher
// directory and a Researcher identity. It keeps the default Patient and Guest
// identities for the role-gate cases and gives the invite route a small budget
// so the rate-limit case stays fast.
// Parameters: t is the owning test.
// Returns the app and the fake directory.
func newResearchResearchersApp(t *testing.T) (*harness.App, *fakeResearcherDirectory) {
	t.Helper()
	app := harness.NewApp(t, harness.WithIdentity(constvars.KonsulinRoleResearcher, testkit.Identity{
		UserID:     researchResearcherUID,
		Roles:      []string{constvars.KonsulinRoleResearcher},
		ActiveRole: constvars.KonsulinRoleResearcher,
	}))
	app.Config.Research.ResearcherLookupRateLimit = 20
	app.Config.Research.ResearcherInviteRateLimit = researchInviteLimit

	directory := &fakeResearcherDirectory{
		lookup: &researchers.LookupResult{Status: researchers.StatusNotFound, Affiliations: []researchers.Affiliation{}},
		invite: &researchers.InviteResult{Affiliations: []researchers.Affiliation{}},
	}
	ctrl := controllers.NewResearchController(zap.NewNop(), nil, nil, nil).WithResearchers(directory)
	router := chi.NewRouter()
	routers.SetupRoutes(router, app.Config, zap.NewNop(), app.Middlewares, routers.Controllers{
		Research: ctrl,
		Gateway:  app.Gateway,
	})
	app.Router = router
	return app, directory
}

// TestResearchResearchersContract covers the collaborating-researcher routes
// through the real router: a Researcher gets the raw lookup JSON, Patient and
// Guest callers are rejected on both routes, and the invite route enforces its
// own per-caller budget while the lookup route stays available.
func TestResearchResearchersContract(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"the collaborating-researcher lookup and invite routes through the real router",
		"a Researcher lookup returns the raw lookup JSON | Patient and Guest callers are rejected on both routes | the invite route answers 429 after its per-caller budget while lookup stays available")

	t.Run("researcher lookup returns raw JSON", func(t *testing.T) {
		t.Parallel()
		harness.Scenario(t, "researcher lookup returns raw JSON",
			"status is 200 | the body is the raw lookup result without the response envelope | no email is exposed")

		app, directory := newResearchResearchersApp(t)
		directory.lookup = &researchers.LookupResult{
			Status:         researchers.StatusResearcher,
			PractitionerID: "prac-1",
			Name:           "Dr. Example",
			Affiliations: []researchers.Affiliation{{
				PractitionerRoleID: "role-1",
				OrganizationID:     "org-1",
				OrganizationName:   "Example Clinic",
			}},
		}

		target := researchResearchersPath + "?email=" + url.QueryEscape("Doc@Example.COM")
		status, _, body := app.As(constvars.KonsulinRoleResearcher).Do(http.MethodGet, target, nil)
		require.Equal(t, http.StatusOK, status, "body: %v", body)

		payload, ok := body.(map[string]any)
		require.True(t, ok, "body must decode to a JSON object, got: %v", body)
		assert.Equal(t, researchers.StatusResearcher, payload["status"])
		assert.Equal(t, "prac-1", payload["practitionerId"])
		assert.Equal(t, "Dr. Example", payload["name"])
		assert.NotContains(t, payload, "success", "the answer must not carry the response envelope")
		assert.NotContains(t, payload, "data", "the answer must not carry the response envelope")
		assert.NotContains(t, payload, "email", "the answer must never expose the email")

		affiliations, ok := payload["affiliations"].([]any)
		require.True(t, ok, "affiliations must be a JSON array")
		require.Len(t, affiliations, 1)
		first, ok := affiliations[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "role-1", first["practitionerRoleId"])
		assert.Equal(t, "org-1", first["organizationId"])
		assert.Equal(t, "Example Clinic", first["organizationName"])
		assert.Equal(t, []string{"Doc@Example.COM"}, directory.recordedLookups())
	})

	t.Run("patient and guest are rejected on both routes", func(t *testing.T) {
		t.Parallel()
		harness.Scenario(t, "patient and guest are rejected on both routes",
			"both identities get 401 or 403 on lookup and invite | the directory is never called")

		app, directory := newResearchResearchersApp(t)
		body := []byte(`{"email":"doc@example.com","organizations":[{"id":"org-1"}]}`)
		callers := []string{constvars.KonsulinRolePatient, constvars.KonsulinRoleGuest}

		for _, caller := range callers {
			lookupStatus, _, lookupBody := app.As(caller).Do(http.MethodGet,
				researchResearchersPath+"?email=doc@example.com", nil)
			assert.True(t, lookupStatus == http.StatusUnauthorized || lookupStatus == http.StatusForbidden,
				"%s lookup must be rejected, got %d body: %v", caller, lookupStatus, lookupBody)

			inviteStatus, _, inviteBody := app.As(caller).Do(http.MethodPost, researchResearchersPath, body)
			assert.True(t, inviteStatus == http.StatusUnauthorized || inviteStatus == http.StatusForbidden,
				"%s invite must be rejected, got %d body: %v", caller, inviteStatus, inviteBody)
		}

		assert.Empty(t, directory.recordedLookups(), "the directory must not run for rejected callers")
		assert.Empty(t, directory.recordedInvites(), "the directory must not run for rejected callers")
	})

	t.Run("invite limit is independent from lookup", func(t *testing.T) {
		t.Parallel()
		harness.Scenario(t, "invite limit is independent from lookup",
			"the invite route answers 429 once the caller exceeds its budget | the lookup route stays available")

		app, directory := newResearchResearchersApp(t)
		directory.invite = &researchers.InviteResult{
			PractitionerID: "prac-1",
			Name:           "Dr. Example",
			Created:        true,
			Invited:        true,
			Affiliations:   []researchers.Affiliation{},
		}
		body := []byte(`{"email":"doc@example.com","name":"Dr. Example","organizations":[{"id":"org-1"}]}`)

		for attempt := 0; attempt < researchInviteLimit; attempt++ {
			status, _, inviteBody := app.As(constvars.KonsulinRoleResearcher).
				Do(http.MethodPost, researchResearchersPath, body)
			require.Equal(t, http.StatusOK, status, "invite %d must succeed, body: %v", attempt, inviteBody)
		}

		status, _, limitedBody := app.As(constvars.KonsulinRoleResearcher).
			Do(http.MethodPost, researchResearchersPath, body)
		assert.Equal(t, http.StatusTooManyRequests, status,
			"the invite route must reject beyond its budget, body: %v", limitedBody)

		lookupStatus, _, lookupBody := app.As(constvars.KonsulinRoleResearcher).
			Do(http.MethodGet, researchResearchersPath+"?email=doc@example.com", nil)
		assert.Equal(t, http.StatusOK, lookupStatus,
			"the lookup route keeps its own budget, body: %v", lookupBody)
		assert.Len(t, directory.recordedInvites(), researchInviteLimit,
			"the limited call must not reach the directory")
	})
}
