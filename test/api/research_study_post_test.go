package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/middlewares"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/konsulin-care/konsulin-api/internal/testkit"
	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	studyResearcherUID  = "researcher-user"
	studySuperadminUID  = "superadmin-user"
	studyPractitionerID = "prac-researcher"
	studyOtherPracID    = "prac-other"
	studyRoleID         = "role-researcher"
	studyInactiveRoleID = "role-inactive"
	studyAdminRoleID    = "role-clinic-admin"
	studyForeignRoleID  = "role-foreign"
	studyOrgID          = "org-collaborator"
	studyPath           = "/fhir/ResearchStudy"
)

// studyRole renders a PractitionerRole resource.
// Parameters: id is the role id; practitionerID the owning Practitioner; active
// is the FHIR active flag; system and code are the role coding.
// Returns: the resource map.
func studyRole(id, practitionerID string, active bool, system, code string) map[string]any {
	return map[string]any{
		"resourceType": constvars.ResourcePractitionerRole,
		"id":           id,
		"active":       active,
		"practitioner": map[string]any{"reference": constvars.FHIRRefPrefixPractitioner + practitionerID},
		"organization": map[string]any{"reference": constvars.ResourceOrganization + "/" + studyOrgID},
		"code": []any{map[string]any{"coding": []any{
			map[string]any{"system": system, "code": code},
		}}},
	}
}

// studyAssociatedParty renders one associatedParty extension.
// Parameters: role is the party-role code; party is the party reference.
// Returns: the extension map.
func studyAssociatedParty(role, party string) map[string]any {
	return map[string]any{
		"url": constvars.FhirResearchStudyAssociatedPartyExtensionURL,
		"extension": []any{
			map[string]any{"url": "role", "valueCodeableConcept": map[string]any{"coding": []any{
				map[string]any{"system": constvars.FhirResearchStudyPartyRoleSystem, "code": role},
			}}},
			map[string]any{"url": "party", "valueReference": map[string]any{"reference": party}},
		},
	}
}

// studyResource renders a ResearchStudy body.
// Parameters: id is the study id ("" omits it); pi is the principalInvestigator
// reference ("" omits it); collaborators are associatedParty party references;
// tags are "system|code" meta.tag entries.
// Returns: the resource map.
func studyResource(id, pi string, collaborators, tags []string) map[string]any {
	resource := map[string]any{"resourceType": constvars.ResourceResearchStudy, "status": "active"}
	if id != "" {
		resource["id"] = id
	}
	if pi != "" {
		resource["principalInvestigator"] = map[string]any{"reference": pi}
	}
	extensions := make([]any, 0, len(collaborators))
	for _, party := range collaborators {
		extensions = append(extensions, studyAssociatedParty(constvars.FhirResearchStudyPartyRoleCollaborator, party))
	}
	resource["extension"] = extensions
	tagEntries := make([]any, 0, len(tags))
	for _, tag := range tags {
		parts := strings.SplitN(tag, "|", 2)
		tagEntries = append(tagEntries, map[string]any{"system": parts[0], "code": parts[1]})
	}
	resource["meta"] = map[string]any{"tag": tagEntries}
	return resource
}

// studyCollaboratorTag renders a collaborator meta.tag entry.
// Parameters: system is the tag system; id is the bare resource id.
// Returns: the "system|code" literal.
func studyCollaboratorTag(system, id string) string { return system + "|" + id }

// studyBlaze seeds the practitioner roles and organizations the study tests
// resolve against.
func studyBlaze(t *testing.T) *blazefake.Server {
	t.Helper()
	server := blazefake.NewStrict(t)
	practitioner := map[string]any{"resourceType": constvars.ResourcePractitioner, "id": studyPractitionerID, "active": true}
	server.Seed(practitioner)
	server.Seed(map[string]any{"resourceType": constvars.ResourceOrganization, "id": studyOrgID, "active": true})
	server.Seed(studyRole(studyRoleID, studyPractitionerID, true,
		constvars.FhirPractitionerRoleSystemHL7, constvars.FhirPractitionerRoleCodeResearcher))
	server.Seed(studyRole(studyInactiveRoleID, studyPractitionerID, false,
		constvars.FhirPractitionerRoleSystemHL7, constvars.FhirPractitionerRoleCodeResearcher))
	server.Seed(studyRole(studyAdminRoleID, studyPractitionerID, true,
		constvars.FhirPractitionerRoleSystemSnomed, constvars.FhirPractitionerRoleCodeAdministrativeStaff))
	server.Seed(studyRole(studyForeignRoleID, studyOtherPracID, true,
		constvars.FhirPractitionerRoleSystemHL7, constvars.FhirPractitionerRoleCodeResearcher))
	return server
}

// studyRoleClient resolves PractitionerRoles against the fake Blaze server. The
// production constructor keeps a process-wide singleton bound to the first base
// URL it sees, so tests install this live client instead. It embeds the
// production interface so unused methods fail loudly if ever called.
type studyRoleClient struct {
	contracts.PractitionerRoleFhirClient
	baseURL string
}

// FindPractitionerRoleByPractitionerID searches the fake Blaze server for the
// practitioner's roles.
// Parameters: ctx is the request context; practitionerID is the Practitioner id.
// Returns: the decoded roles, or an error when the lookup fails.
func (c *studyRoleClient) FindPractitionerRoleByPractitionerID(ctx context.Context, practitionerID string) ([]fhir_dto.PractitionerRole, error) {
	query := url.Values{"practitioner": {constvars.FHIRRefPrefixPractitioner + practitionerID}}
	target := c.baseURL + "/" + constvars.ResourcePractitionerRole + "?" + query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("practitioner role search returned %d", resp.StatusCode)
	}
	var bundle fhir_dto.FHIRBundle
	if err := json.NewDecoder(resp.Body).Decode(&bundle); err != nil {
		return nil, err
	}
	roles := make([]fhir_dto.PractitionerRole, 0, len(bundle.Entry))
	for _, entry := range bundle.Entry {
		var role fhir_dto.PractitionerRole
		if err := json.Unmarshal(entry.Resource, &role); err != nil {
			return nil, err
		}
		roles = append(roles, role)
	}
	return roles, nil
}

// studyApp boots the stack over the fake Blaze server with the live role client
// installed (the harness leaves it nil) and a Researcher session bound to
// studyPractitionerID.
func studyApp(t *testing.T, server *blazefake.Server) *harness.App {
	t.Helper()
	app := harness.NewApp(t,
		harness.WithBlaze(server),
		harness.WithIdentity(constvars.KonsulinRoleResearcher, testkit.Identity{
			UserID:     studyResearcherUID,
			Roles:      []string{constvars.KonsulinRoleResearcher},
			ActiveRole: constvars.KonsulinRoleResearcher,
		}),
		harness.WithPractitionerID(studyResearcherUID, studyPractitionerID),
		harness.WithIdentity(constvars.KonsulinRoleSuperadmin, testkit.Identity{
			UserID:     studySuperadminUID,
			Roles:      []string{constvars.KonsulinRoleSuperadmin},
			ActiveRole: constvars.KonsulinRoleSuperadmin,
		}),
	)
	app.Middlewares.PractitionerRoleFhirClient = &studyRoleClient{baseURL: app.Config.FHIR.BaseUrl}
	return app
}

// studyWrites returns the ResearchStudy writes the fake Blaze observed.
// Parameters: app is the booted stack.
// Returns: the recorded write requests (collection and instance paths).
func studyWrites(app *harness.App) []blazefake.Recorded {
	var writes []blazefake.Recorded
	for _, recorded := range app.Blaze.Requests() {
		if !strings.HasPrefix(recorded.Path, studyPath) {
			continue
		}
		if recorded.Method == http.MethodPost || recorded.Method == http.MethodPut {
			writes = append(writes, recorded)
		}
	}
	return writes
}

// requireEnvelopeStatus asserts the standard error envelope carries the status.
// Parameters: t is the owning test; body is the decoded response; status is the
// expected HTTP status.
func requireEnvelopeStatus(t *testing.T, body any, status int) {
	t.Helper()
	envelope, ok := body.(map[string]any)
	require.True(t, ok, "the error must be the standard envelope: %v", body)
	assert.Equal(t, false, envelope["success"])
	assert.Equal(t, float64(status), envelope["status_code"])
}

// TestResearchStudyPostPrincipalInvestigator asserts a Researcher may only
// create a study whose principalInvestigator is one of their active researcher
// PractitionerRoles.
func TestResearchStudyPostPrincipalInvestigator(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"a Researcher may only create a ResearchStudy whose principalInvestigator is one of their active researcher PractitionerRoles",
		"an own active researcher role reaches Blaze with 201 | a foreign, inactive, non-researcher or Practitioner principal investigator is rejected with 403 | a missing principal investigator is rejected with 403 before any Blaze lookup")

	tests := []struct {
		name         string
		pi           string
		allowed      bool
		blazeQueried bool
	}{
		{name: "own active researcher role", pi: "PractitionerRole/" + studyRoleID, allowed: true},
		{name: "another practitioners role", pi: "PractitionerRole/" + studyForeignRoleID, blazeQueried: true},
		{name: "own inactive researcher role", pi: "PractitionerRole/" + studyInactiveRoleID, blazeQueried: true},
		{name: "own role without the researcher coding", pi: "PractitionerRole/" + studyAdminRoleID, blazeQueried: true},
		{name: "practitioner principal investigator", pi: "Practitioner/" + studyPractitionerID},
		{name: "missing principal investigator", pi: ""},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, tc.name, fmt.Sprintf("principalInvestigator %q results in %v", tc.pi, tc.allowed))
			app := studyApp(t, studyBlaze(t))
			app.Blaze.ResetRequests()
			body := studyResource("", tc.pi, nil, nil)
			status, _, response := app.As(constvars.KonsulinRoleResearcher).
				Do(http.MethodPost, studyPath, mustJSON(t, body))

			if tc.allowed {
				require.Equal(t, http.StatusCreated, status, "body: %v", response)
				assert.Len(t, studyWrites(app), 1, "the study must reach Blaze")
				return
			}
			require.Equal(t, http.StatusForbidden, status, "body: %v", response)
			assert.Empty(t, studyWrites(app), "a rejected study must not reach Blaze")
			if !tc.blazeQueried {
				assert.Empty(t, app.Blaze.Requests(), "the rule must reject before any FHIR lookup")
			}
		})
	}
}

// TestResearchStudyCollaboratorIndexMismatch asserts a study whose collaborator
// tags do not mirror its collaborator extensions is rejected with 422 for both
// single requests and transaction-bundle entries.
func TestResearchStudyCollaboratorIndexMismatch(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"a ResearchStudy whose collaborator tags do not mirror its collaborator extensions is rejected with 422 for both single requests and transaction-bundle entries",
		"a single POST with a missing collaborator tag is rejected with 422 and never reaches Blaze | a single PUT with an extra collaborator tag is rejected with 422 and never reaches Blaze | a transaction-bundle entry with the same mismatch is rejected with 422")

	orgTag := constvars.FhirResearchStudyCollaboratorOrganizationTagSystem
	collaborator := constvars.ResourceOrganization + "/" + studyOrgID

	t.Run("single POST", func(t *testing.T) {
		t.Parallel()
		app := studyApp(t, studyBlaze(t))
		app.Blaze.ResetRequests()
		body := studyResource("", "PractitionerRole/"+studyRoleID, []string{collaborator}, nil)
		status, _, response := app.As(constvars.KonsulinRoleResearcher).
			Do(http.MethodPost, studyPath, mustJSON(t, body))
		require.Equal(t, http.StatusUnprocessableEntity, status, "body: %v", response)
		requireEnvelopeStatus(t, response, http.StatusUnprocessableEntity)
		assert.Empty(t, app.Blaze.Requests(), "the mismatch must be detected before any FHIR lookup")
	})

	t.Run("single PUT", func(t *testing.T) {
		t.Parallel()
		app := studyApp(t, studyBlaze(t))
		app.Blaze.ResetRequests()
		tags := []string{studyCollaboratorTag(orgTag, studyOrgID), studyCollaboratorTag(orgTag, "org-extra")}
		body := studyResource("study-tagged", "PractitionerRole/"+studyRoleID, []string{collaborator}, tags)
		status, _, response := app.As(constvars.KonsulinRoleResearcher).
			Do(http.MethodPut, studyPath+"/study-tagged", mustJSON(t, body))
		require.Equal(t, http.StatusUnprocessableEntity, status, "body: %v", response)
		requireEnvelopeStatus(t, response, http.StatusUnprocessableEntity)
		assert.Empty(t, app.Blaze.Requests(), "the mismatch must be detected before any FHIR lookup")
	})

	t.Run("transaction bundle", func(t *testing.T) {
		t.Parallel()
		app := studyApp(t, studyBlaze(t))
		app.Blaze.ResetRequests()
		resource := studyResource("", "PractitionerRole/"+studyRoleID, []string{collaborator}, nil)
		bundle := map[string]any{
			"resourceType": constvars.ResourceBundle,
			"type":         "transaction",
			"entry": []any{map[string]any{
				"request":  map[string]any{"method": http.MethodPost, "url": constvars.ResourceResearchStudy},
				"resource": resource,
			}},
		}
		status, _, response := app.As(constvars.KonsulinRoleResearcher).
			Do(http.MethodPost, "/fhir", mustJSON(t, bundle))
		require.Equal(t, http.StatusUnprocessableEntity, status, "body: %v", response)
		requireEnvelopeStatus(t, response, http.StatusUnprocessableEntity)
		assert.Empty(t, app.Blaze.Requests(), "the mismatch must be detected before any FHIR lookup")
	})
}

// TestResearchStudyWriteSuperadminBypass asserts a Superadmin session and the
// Superadmin API key may write studies regardless of the principal investigator
// and collaborator tag rules.
func TestResearchStudyWriteSuperadminBypass(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"a Superadmin session and the Superadmin API key may write ResearchStudies regardless of the principal investigator and collaborator tag rules",
		"a Superadmin session POST reaches Blaze with 201 | a Superadmin session PUT reaches Blaze with 201 | the Superadmin API key reaches Blaze with 201")

	foreignPI := "PractitionerRole/" + studyForeignRoleID
	collaborator := constvars.ResourceOrganization + "/" + studyOrgID

	t.Run("session POST", func(t *testing.T) {
		t.Parallel()
		app := studyApp(t, studyBlaze(t))
		app.Blaze.ResetRequests()
		body := studyResource("", foreignPI, []string{collaborator}, nil)
		status, _, response := app.As(constvars.KonsulinRoleSuperadmin).
			Do(http.MethodPost, studyPath, mustJSON(t, body))
		require.Equal(t, http.StatusCreated, status, "body: %v", response)
	})

	t.Run("session PUT", func(t *testing.T) {
		t.Parallel()
		app := studyApp(t, studyBlaze(t))
		app.Blaze.Seed(studyResource("study-foreign", foreignPI, nil, nil))
		app.Blaze.ResetRequests()
		body := studyResource("study-foreign", foreignPI, []string{collaborator}, nil)
		status, _, response := app.As(constvars.KonsulinRoleSuperadmin).
			Do(http.MethodPut, studyPath+"/study-foreign", mustJSON(t, body))
		// The fake Blaze answers an instance PUT with create semantics (201).
		require.Equal(t, http.StatusCreated, status, "body: %v", response)
		assert.Len(t, studyWrites(app), 1, "the update must reach Blaze")
	})

	t.Run("api key POST", func(t *testing.T) {
		t.Parallel()
		app := studyApp(t, studyBlaze(t))
		app.Blaze.ResetRequests()
		body := studyResource("", foreignPI, []string{collaborator}, nil)
		status, _, response := app.As().
			WithHeader(middlewares.HeaderAPIKey, app.Config.App.SuperadminAPIKey).
			Do(http.MethodPost, studyPath, mustJSON(t, body))
		require.Equal(t, http.StatusCreated, status, "body: %v", response)
	})
}
