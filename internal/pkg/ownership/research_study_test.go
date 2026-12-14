package ownership

import (
	"errors"
	"strings"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// associatedPartyExtension renders one root associatedParty extension.
// Parameters: role is the party-role code; party is the party reference.
// Returns: the extension JSON.
func associatedPartyExtension(role, party string) string {
	return `{"url":"` + constvars.FhirResearchStudyAssociatedPartyExtensionURL + `","extension":[` +
		`{"url":"role","valueCodeableConcept":{"coding":[{"system":"` + constvars.FhirResearchStudyPartyRoleSystem + `","code":"` + role + `"}]}},` +
		`{"url":"party","valueReference":{"reference":"` + party + `"}}]}`
}

// collaboratorStudy renders a ResearchStudy body from collaborator references
// and meta.tag entries.
// Parameters: parties are collaborator party references; roleParties are
// associatedParty entries carrying another role; tags are "system|code" pairs.
// Returns: the resource JSON.
func collaboratorStudy(parties, roleParties []string, tags []string) string {
	extensions := make([]string, 0, len(parties)+len(roleParties))
	for _, party := range parties {
		extensions = append(extensions, associatedPartyExtension(constvars.FhirResearchStudyPartyRoleCollaborator, party))
	}
	for _, party := range roleParties {
		extensions = append(extensions, associatedPartyExtension("sponsor", party))
	}
	tagEntries := make([]string, 0, len(tags))
	for _, tag := range tags {
		system, code := splitTag(tag)
		tagEntries = append(tagEntries, `{"system":"`+system+`","code":"`+code+`"}`)
	}
	return `{"resourceType":"ResearchStudy","extension":[` + strings.Join(extensions, ",") +
		`],"meta":{"tag":[` + strings.Join(tagEntries, ",") + `]}}`
}

// splitTag splits a "system|code" tag literal.
// Parameters: tag is the literal.
// Returns: the system and code halves.
func splitTag(tag string) (system, code string) {
	if idx := strings.Index(tag, "|"); idx >= 0 {
		return tag[:idx], tag[idx+1:]
	}
	return tag, ""
}

func TestValidateCollaboratorIndex(t *testing.T) {
	t.Parallel()
	orgTag := constvars.FhirResearchStudyCollaboratorOrganizationTagSystem
	roleTag := constvars.FhirResearchStudyCollaboratorPractitionerRoleTagSystem
	unrelatedTag := constvars.FhirResearchRecruitedByOrganizationTagSystem

	tests := []struct {
		name     string
		body     string
		mismatch bool
	}{
		{
			name: "no collaborators and no tags",
			body: collaboratorStudy(nil, nil, nil),
		},
		{
			name: "organization collaborator mirrored into the org tag",
			body: collaboratorStudy([]string{"Organization/org-1"}, nil, []string{orgTag + "|org-1"}),
		},
		{
			name: "real organization ids from the organization-create endpoint validate with matching tags",
			body: collaboratorStudy(
				[]string{"Organization/ror-0116zj450", "Organization/DITH27EVB2RGWTBL"}, nil,
				[]string{orgTag + "|ror-0116zj450", orgTag + "|DITH27EVB2RGWTBL"},
			),
		},
		{
			name: "practitioner role collaborator mirrored into the role tag",
			body: collaboratorStudy([]string{"PractitionerRole/role-1"}, nil, []string{roleTag + "|role-1"}),
		},
		{
			name: "organization and role collaborators together",
			body: collaboratorStudy(
				[]string{"Organization/org-1", "PractitionerRole/role-1"}, nil,
				[]string{roleTag + "|role-1", orgTag + "|org-1"},
			),
		},
		{
			name: "duplicate collaborator parties collapse",
			body: collaboratorStudy([]string{"Organization/org-1", "Organization/org-1"}, nil, []string{orgTag + "|org-1"}),
		},
		{
			name: "other tags and non-collaborator roles are ignored",
			body: collaboratorStudy(
				[]string{"Organization/org-1"}, []string{"Organization/org-2"},
				[]string{orgTag + "|org-1", "http://konsulin.care/fhir/CodeSystem/research-publishable|true", unrelatedTag + "|org-9"},
			),
		},
		{
			name:     "missing collaborator tag",
			body:     collaboratorStudy([]string{"Organization/org-1"}, nil, nil),
			mismatch: true,
		},
		{
			name:     "extra collaborator tag without an extension",
			body:     collaboratorStudy(nil, nil, []string{orgTag + "|org-1"}),
			mismatch: true,
		},
		{
			name:     "tag system does not match the party type",
			body:     collaboratorStudy([]string{"Organization/org-1"}, nil, []string{roleTag + "|org-1"}),
			mismatch: true,
		},
		{
			name:     "collaborator party is neither organization nor practitioner role",
			body:     collaboratorStudy([]string{"Practitioner/prac-1"}, nil, nil),
			mismatch: true,
		},
		{
			name:     "missing and extra references at once",
			body:     collaboratorStudy([]string{"Organization/org-1"}, nil, []string{orgTag + "|org-2"}),
			mismatch: true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateCollaboratorIndex([]byte(tc.body))
			if !tc.mismatch {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.True(t, errors.Is(err, ErrCollaboratorIndexMismatch), "err = %v", err)
		})
	}
}

func TestValidateCollaboratorIndex_MismatchNamesReferences(t *testing.T) {
	t.Parallel()
	orgTag := constvars.FhirResearchStudyCollaboratorOrganizationTagSystem
	body := collaboratorStudy([]string{"Organization/org-1"}, nil, []string{orgTag + "|org-2"})

	err := ValidateCollaboratorIndex([]byte(body))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Organization/org-1", "missing reference must be named")
	assert.Contains(t, err.Error(), "Organization/org-2", "extra reference must be named")
}

func TestValidateCollaboratorIndex_InvalidJSON(t *testing.T) {
	t.Parallel()
	assert.Error(t, ValidateCollaboratorIndex([]byte(`{"resourceType":`)))
}
