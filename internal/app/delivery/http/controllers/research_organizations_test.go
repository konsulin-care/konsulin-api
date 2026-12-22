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

// fakeOrganizationCreator records CreateOrganizations calls and returns a fixed
// result.
type fakeOrganizationCreator struct {
	inputs []researchers.OrganizationCreateInput
	result *researchers.OrganizationCreateResult
	err    error
}

// Lookup is unused by the organization tests; it satisfies ResearcherDirectory.
func (f *fakeOrganizationCreator) Lookup(_ context.Context, _ string) (*researchers.LookupResult, error) {
	return &researchers.LookupResult{Status: researchers.StatusNotFound}, nil
}

// Invite is unused by the organization tests; it satisfies ResearcherDirectory.
func (f *fakeOrganizationCreator) Invite(_ context.Context, _ researchers.InviteInput) (*researchers.InviteResult, error) {
	return &researchers.InviteResult{}, nil
}

// CreateOrganizations records the inputs and returns the configured result.
func (f *fakeOrganizationCreator) CreateOrganizations(_ context.Context, inputs []researchers.OrganizationCreateInput) (*researchers.OrganizationCreateResult, error) {
	f.inputs = append(f.inputs, inputs...)
	return f.result, f.err
}

// serveOrganizationCreate mounts the create handler and runs one request.
func serveOrganizationCreate(t *testing.T, ctrl *ResearchController, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	mux := chi.NewRouter()
	mux.Post("/research/organizations", ctrl.CreateOrganizations)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// TestCreateOrganizationsRejectsNonResearcher covers the first assertion: a
// non-Researcher caller gets 403 and the directory is never called.
func TestCreateOrganizationsRejectsNonResearcher(t *testing.T) {
	fake := &fakeOrganizationCreator{result: &researchers.OrganizationCreateResult{}}
	ctrl := NewResearchController(zap.NewNop(), nil, nil, nil).WithResearchers(fake)

	req := researchRequest("pat-1", http.MethodPost, "/research/organizations",
		`{"organizations":[{"key":"manual:1","name":"Example Clinic"}]}`, constvars.KonsulinRolePatient)
	rec := serveOrganizationCreate(t, ctrl, req)

	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Empty(t, fake.inputs, "the directory must not run for a non-Researcher")
}

// TestCreateOrganizationsErrorStatuses covers the second assertion: malformed
// JSON gets 400 and a missing directory gets 503.
func TestCreateOrganizationsErrorStatuses(t *testing.T) {
	t.Run("malformed json", func(t *testing.T) {
		fake := &fakeOrganizationCreator{result: &researchers.OrganizationCreateResult{}}
		ctrl := NewResearchController(zap.NewNop(), nil, nil, nil).WithResearchers(fake)

		req := researchRequest("res-1", http.MethodPost, "/research/organizations",
			`{"organizations":`, constvars.KonsulinRoleResearcher)
		rec := serveOrganizationCreate(t, ctrl, req)

		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	})

	t.Run("missing directory", func(t *testing.T) {
		ctrl := NewResearchController(zap.NewNop(), nil, nil, nil)

		req := researchRequest("res-1", http.MethodPost, "/research/organizations",
			`{"organizations":[]}`, constvars.KonsulinRoleResearcher)
		rec := serveOrganizationCreate(t, ctrl, req)

		require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	})
}

// TestCreateOrganizationsWritesRawResolvedJSON covers the third assertion: a
// Researcher gets 200 with the raw resolved map and no response envelope.
func TestCreateOrganizationsWritesRawResolvedJSON(t *testing.T) {
	fake := &fakeOrganizationCreator{result: &researchers.OrganizationCreateResult{
		Resolved: map[string]string{"ror:02mhbdp94": "ror-02mhbdp94"},
	}}
	ctrl := NewResearchController(zap.NewNop(), nil, nil, nil).WithResearchers(fake)

	req := researchRequest("res-1", http.MethodPost, "/research/organizations",
		`{"organizations":[{"key":"ror:02mhbdp94","rorId":"02mhbdp94","name":"Example University"}]}`,
		constvars.KonsulinRoleResearcher)
	rec := serveOrganizationCreate(t, ctrl, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	require.Len(t, fake.inputs, 1)
	assert.Equal(t, "ror:02mhbdp94", fake.inputs[0].Key)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &decoded))
	resolved, ok := decoded["resolved"].(map[string]any)
	require.True(t, ok, "the answer must carry the resolved map")
	assert.Equal(t, "ror-02mhbdp94", resolved["ror:02mhbdp94"])
	assert.NotContains(t, decoded, "success", "the answer must not carry the response envelope")
	assert.NotContains(t, decoded, "data", "the answer must not carry the response envelope")
}
