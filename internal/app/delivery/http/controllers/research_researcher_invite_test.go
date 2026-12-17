package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/services/core/researchers"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// fakeResearcherInviter records Invite calls and returns a fixed result.
type fakeResearcherInviter struct {
	invited []researchers.InviteInput
	result  *researchers.InviteResult
	err     error
}

// Lookup is unused by the invite tests; it satisfies ResearcherDirectory.
func (f *fakeResearcherInviter) Lookup(_ context.Context, _ string) (*researchers.LookupResult, error) {
	return &researchers.LookupResult{Status: researchers.StatusNotFound}, nil
}

// Invite records the input and returns the configured result or error.
func (f *fakeResearcherInviter) Invite(_ context.Context, input researchers.InviteInput) (*researchers.InviteResult, error) {
	f.invited = append(f.invited, input)
	return f.result, f.err
}

// CreateOrganizations is unused by the invite tests; it satisfies ResearcherDirectory.
func (f *fakeResearcherInviter) CreateOrganizations(_ context.Context, _ []researchers.OrganizationCreateInput) (*researchers.OrganizationCreateResult, error) {
	return &researchers.OrganizationCreateResult{}, nil
}

// serveInvite mounts the invite handler and runs one request.
func serveInvite(t *testing.T, ctrl *ResearchController, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	mux := chi.NewRouter()
	mux.Post("/research/researchers", ctrl.InviteResearcher)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// inviteBody is the valid POST body shared by the invite tests.
const inviteBody = `{"email":"doc@example.com","name":"Dr. Example","organizations":[{"id":"org-1"}]}`

// TestInviteResearcherRejectsNonResearcher covers the first assertion: a
// non-Researcher caller gets 403 and the directory is never called.
func TestInviteResearcherRejectsNonResearcher(t *testing.T) {
	fake := &fakeResearcherInviter{result: &researchers.InviteResult{}}
	ctrl := NewResearchController(zap.NewNop(), nil, nil, nil).WithResearchers(fake)

	req := researchRequest("pat-1", http.MethodPost, "/research/researchers", inviteBody,
		constvars.KonsulinRolePatient)
	rec := serveInvite(t, ctrl, req)

	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Empty(t, fake.invited, "the directory must not run for a non-Researcher")
}

// TestInviteResearcherErrorStatuses covers the second assertion: malformed JSON
// gets 400 and a usecase 422 error is returned as 422.
func TestInviteResearcherErrorStatuses(t *testing.T) {
	unknownOrganization := exceptions.BuildNewCustomError(nil, http.StatusUnprocessableEntity,
		"organization not found", "RESEARCHER_ORGANIZATION_NOT_FOUND")

	cases := []struct {
		name    string
		body    string
		fakeErr error
		want    int
	}{
		{
			name: "malformed json",
			body: `{"email":`,
			want: http.StatusBadRequest,
		},
		{
			name:    "usecase unknown organization",
			body:    inviteBody,
			fakeErr: unknownOrganization,
			want:    http.StatusUnprocessableEntity,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeResearcherInviter{result: &researchers.InviteResult{}, err: tc.fakeErr}
			ctrl := NewResearchController(zap.NewNop(), nil, nil, nil).WithResearchers(fake)

			req := researchRequest("res-1", http.MethodPost, "/research/researchers", tc.body,
				constvars.KonsulinRoleResearcher)
			rec := serveInvite(t, ctrl, req)

			require.Equal(t, tc.want, rec.Code, rec.Body.String())
		})
	}
}

// TestInviteResearcherWritesRawInviteJSON covers the third assertion: a
// Researcher gets 200 with the raw invite JSON and the usecase receives the
// session uid as the caller, never a body-supplied one.
func TestInviteResearcherWritesRawInviteJSON(t *testing.T) {
	fake := &fakeResearcherInviter{result: &researchers.InviteResult{
		PractitionerID: "prac-1",
		Name:           "Dr. Example",
		Created:        true,
		Invited:        true,
		Affiliations: []researchers.Affiliation{
			{
				PractitionerRoleID: "role-1",
				OrganizationID:     "org-1",
				OrganizationName:   "Example Clinic",
			},
		},
	}}
	ctrl := NewResearchController(zap.NewNop(), nil, nil, nil).WithResearchers(fake)

	body := `{"email":"doc@example.com","name":"Dr. Example","callerUid":"spoofed-1",` +
		`"organizations":[{"id":"org-1"}]}`
	req := researchRequest("res-1", http.MethodPost, "/research/researchers", body,
		constvars.KonsulinRoleResearcher)
	rec := serveInvite(t, ctrl, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	require.Len(t, fake.invited, 1)
	assert.Equal(t, "res-1", fake.invited[0].CallerUID, "the caller must come from the session")
	assert.Equal(t, "doc@example.com", fake.invited[0].Email)
	require.Len(t, fake.invited[0].Organizations, 1)
	assert.Equal(t, "org-1", fake.invited[0].Organizations[0].ID)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &decoded))
	assert.Equal(t, "prac-1", decoded["practitionerId"])
	assert.Equal(t, "Dr. Example", decoded["name"])
	assert.Equal(t, true, decoded["created"])
	assert.Equal(t, true, decoded["invited"])
	assert.NotContains(t, decoded, "success", "the answer must not carry the response envelope")
	assert.NotContains(t, decoded, "data", "the answer must not carry the response envelope")
}
