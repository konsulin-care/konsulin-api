package api

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	studyRolePIStudy   = "study-role-pi"
	studyLegacyPIStudy = "study-legacy-pi"
	studyForeignStudy  = "study-foreign-pi"
	studyNewStudy      = "study-new"
)

// studyPutBlaze seeds the studies the update rules are checked against: one
// owned through a researcher PractitionerRole, one owned through a legacy
// Practitioner principal investigator, and one owned by another researcher.
func studyPutBlaze(t *testing.T) *blazefake.Server {
	t.Helper()
	server := studyBlaze(t)
	server.Seed(studyResource(studyRolePIStudy, "PractitionerRole/"+studyRoleID, nil, nil))
	server.Seed(studyResource(studyLegacyPIStudy, constvars.FHIRRefPrefixPractitioner+studyPractitionerID, nil, nil))
	server.Seed(studyResource(studyForeignStudy, "PractitionerRole/"+studyForeignRoleID, nil, nil))
	return server
}

// studyStoredPrincipalInvestigator reads a study's stored principalInvestigator
// through the public read path.
// Parameters: t is the owning test; app is the booted stack; id is the study id.
// Returns: the stored principalInvestigator reference.
func studyStoredPrincipalInvestigator(t *testing.T, app *harness.App, id string) string {
	t.Helper()
	status, _, body := app.As(constvars.KonsulinRoleResearcher).
		Do(http.MethodGet, studyPath+"/"+id, nil)
	require.Equal(t, http.StatusOK, status, "the study must stay readable, body: %v", body)
	resource, ok := body.(map[string]any)
	require.True(t, ok, "the study must decode to an object: %v", body)
	pi, _ := resource["principalInvestigator"].(map[string]any)
	reference, _ := pi["reference"].(string)
	return reference
}

// TestResearchStudyPutPrincipalInvestigator asserts only the principal
// investigator may update a study, and the principal investigator cannot be
// transferred.
func TestResearchStudyPutPrincipalInvestigator(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"only the principal investigator may update a ResearchStudy, and the principal investigator cannot be transferred",
		"the owner updates a study through their researcher role or their legacy Practitioner with 201 | a foreign principal investigator is rejected with 403 and the stored study is unchanged | a principal investigator transfer is rejected with 403 and the stored study is unchanged | an update without a study id is rejected with 403 before any Blaze lookup")

	tests := []struct {
		name         string
		path         string
		id           string
		storedPI     string
		bodyPI       string
		allowed      bool
		blazeQueried bool
	}{
		{
			name: "own researcher role", path: studyPath + "/" + studyRolePIStudy, id: studyRolePIStudy,
			storedPI: "PractitionerRole/" + studyRoleID, bodyPI: "PractitionerRole/" + studyRoleID, allowed: true,
		},
		{
			name: "legacy practitioner principal investigator", path: studyPath + "/" + studyLegacyPIStudy, id: studyLegacyPIStudy,
			storedPI: constvars.FHIRRefPrefixPractitioner + studyPractitionerID, bodyPI: constvars.FHIRRefPrefixPractitioner + studyPractitionerID, allowed: true,
		},
		{
			name: "another researchers study", path: studyPath + "/" + studyForeignStudy, id: studyForeignStudy,
			storedPI: "PractitionerRole/" + studyForeignRoleID, bodyPI: "PractitionerRole/" + studyForeignRoleID, blazeQueried: true,
		},
		{
			name: "principal investigator transfer", path: studyPath + "/" + studyRolePIStudy, id: studyRolePIStudy,
			storedPI: "PractitionerRole/" + studyRoleID, bodyPI: "PractitionerRole/" + studyForeignRoleID, blazeQueried: true,
		},
		{
			name: "legacy principal investigator upgraded to a role", path: studyPath + "/" + studyLegacyPIStudy, id: studyLegacyPIStudy,
			storedPI: constvars.FHIRRefPrefixPractitioner + studyPractitionerID, bodyPI: "PractitionerRole/" + studyRoleID, blazeQueried: true,
		},
		{
			name: "no study id in the path", path: studyPath, id: studyRolePIStudy,
			storedPI: "PractitionerRole/" + studyRoleID, bodyPI: "PractitionerRole/" + studyRoleID,
		},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, tc.name, fmt.Sprintf("PUT %s results in %v", tc.path, tc.allowed))
			app := studyApp(t, studyPutBlaze(t))
			app.Blaze.ResetRequests()
			body := studyResource(tc.id, tc.bodyPI, nil, nil)
			status, _, response := app.As(constvars.KonsulinRoleResearcher).
				Do(http.MethodPut, tc.path, mustJSON(t, body))

			if tc.allowed {
				require.Equal(t, http.StatusCreated, status, "body: %v", response)
				assert.Len(t, studyWrites(app), 1, "the update must reach Blaze")
				return
			}
			require.Equal(t, http.StatusForbidden, status, "body: %v", response)
			assert.Empty(t, studyWrites(app), "a rejected update must not reach Blaze")
			if !tc.blazeQueried {
				assert.Empty(t, app.Blaze.Requests(), "the rule must reject before any FHIR lookup")
				return
			}
			assert.Equal(t, tc.storedPI, studyStoredPrincipalInvestigator(t, app, tc.id),
				"the stored study must keep its principal investigator")
		})
	}
}

// TestResearchStudyPutUnknownID asserts a PUT to an id that does not exist is
// treated as a create: it is allowed only when the body names one of the
// caller's researcher roles.
func TestResearchStudyPutUnknownID(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"a PUT to a ResearchStudy id that does not exist is treated as a create",
		"an own researcher role as principalInvestigator reaches Blaze | a foreign researcher role is rejected with 403 and no study is written")

	tests := []struct {
		name    string
		pi      string
		allowed bool
	}{
		{name: "own researcher role", pi: "PractitionerRole/" + studyRoleID, allowed: true},
		{name: "another researchers role", pi: "PractitionerRole/" + studyForeignRoleID},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, tc.name, fmt.Sprintf("upsert with principalInvestigator %q results in %v", tc.pi, tc.allowed))
			app := studyApp(t, studyPutBlaze(t))
			app.Blaze.ResetRequests()
			body := studyResource(studyNewStudy, tc.pi, nil, nil)
			status, _, response := app.As(constvars.KonsulinRoleResearcher).
				Do(http.MethodPut, studyPath+"/"+studyNewStudy, mustJSON(t, body))

			if tc.allowed {
				require.Equal(t, http.StatusCreated, status, "body: %v", response)
				assert.Len(t, studyWrites(app), 1, "the create must reach Blaze")
				return
			}
			require.Equal(t, http.StatusForbidden, status, "body: %v", response)
			assert.Empty(t, studyWrites(app), "a rejected upsert must not reach Blaze")
		})
	}
}
