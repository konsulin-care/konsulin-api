package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/services/core/researchers"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// fakeResearcherDirectory records Lookup calls and returns a fixed result.
type fakeResearcherDirectory struct {
	lookedUp []string
	result   *researchers.LookupResult
	err      error
}

// Lookup records the email and returns the configured result or error.
func (f *fakeResearcherDirectory) Lookup(_ context.Context, email string) (*researchers.LookupResult, error) {
	f.lookedUp = append(f.lookedUp, email)
	return f.result, f.err
}

// Invite is unused by the lookup tests; it satisfies ResearcherDirectory.
func (f *fakeResearcherDirectory) Invite(_ context.Context, _ researchers.InviteInput) (*researchers.InviteResult, error) {
	return &researchers.InviteResult{}, nil
}

// CreateOrganizations is unused by the lookup tests; it satisfies ResearcherDirectory.
func (f *fakeResearcherDirectory) CreateOrganizations(_ context.Context, _ []researchers.OrganizationCreateInput) (*researchers.OrganizationCreateResult, error) {
	return &researchers.OrganizationCreateResult{}, nil
}

// serveLookup mounts the lookup handler and runs one request.
func serveLookup(t *testing.T, ctrl *ResearchController, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	mux := chi.NewRouter()
	mux.Get("/research/researchers", ctrl.LookupResearcher)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// TestLookupResearcherRejectsNonResearcher covers the first assertion: a
// non-Researcher caller gets 403 and the directory is never called.
func TestLookupResearcherRejectsNonResearcher(t *testing.T) {
	fake := &fakeResearcherDirectory{result: &researchers.LookupResult{Status: researchers.StatusNotFound}}
	ctrl := NewResearchController(zap.NewNop(), nil, nil, nil).WithResearchers(fake)

	req := researchRequest("pat-1", http.MethodGet, "/research/researchers?email=a@b.co", "",
		constvars.KonsulinRolePatient)
	rec := serveLookup(t, ctrl, req)

	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Empty(t, fake.lookedUp, "the directory must not run for a non-Researcher")
}

// TestLookupResearcherRejectsBlankEmail covers the second assertion: a
// missing or blank email query gets 400 from a Researcher caller.
func TestLookupResearcherRejectsBlankEmail(t *testing.T) {
	cases := map[string]string{
		"missing": "/research/researchers",
		"empty":   "/research/researchers?email=",
		"blank":   "/research/researchers?email=%20%20%20",
	}
	for name, target := range cases {
		t.Run(name, func(t *testing.T) {
			fake := &fakeResearcherDirectory{result: &researchers.LookupResult{Status: researchers.StatusNotFound}}
			ctrl := NewResearchController(zap.NewNop(), nil, nil, nil).WithResearchers(fake)

			req := researchRequest("res-1", http.MethodGet, target, "",
				constvars.KonsulinRoleResearcher)
			rec := serveLookup(t, ctrl, req)

			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Empty(t, fake.lookedUp, "the directory must not run for a blank email")
		})
	}
}

// TestLookupResearcherWritesRawLookupJSON covers the third assertion: a
// Researcher gets 200 with the raw lookup JSON carrying status and
// affiliations, without envelope and without an email.
func TestLookupResearcherWritesRawLookupJSON(t *testing.T) {
	fake := &fakeResearcherDirectory{result: &researchers.LookupResult{
		Status:         researchers.StatusResearcher,
		PractitionerID: "prac-1",
		Name:           "Dr. Example",
		Affiliations: []researchers.Affiliation{{
			PractitionerRoleID: "role-1",
			OrganizationID:     "org-1",
			OrganizationName:   "Example Clinic",
		}},
	}}
	ctrl := NewResearchController(zap.NewNop(), nil, nil, nil).WithResearchers(fake)

	req := researchRequest("res-1", http.MethodGet, "/research/researchers?email=Doc@Example.COM", "",
		constvars.KonsulinRoleResearcher)
	rec := serveLookup(t, ctrl, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	require.Equal(t, []string{"Doc@Example.COM"}, fake.lookedUp)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, researchers.StatusResearcher, body["status"])
	assert.NotContains(t, body, "success", "the answer must not carry the response envelope")
	assert.NotContains(t, body, "data", "the answer must not carry the response envelope")
	assert.NotContains(t, body, "email", "the answer must never expose the email")

	affiliations, ok := body["affiliations"].([]any)
	require.True(t, ok, "affiliations must be a JSON array")
	require.Len(t, affiliations, 1)
	first, ok := affiliations[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "role-1", first["practitionerRoleId"])
	assert.Equal(t, "org-1", first["organizationId"])
	assert.Equal(t, "Example Clinic", first["organizationName"])
}
