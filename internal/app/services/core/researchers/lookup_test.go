package researchers

import (
	"context"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// researcherCoding builds the HL7 researcher codeable concept.
func researcherCoding() []fhir_dto.CodeableConcept {
	return []fhir_dto.CodeableConcept{{Coding: []fhir_dto.Coding{{
		System: constvars.FhirPractitionerRoleSystemHL7,
		Code:   constvars.FhirPractitionerRoleCodeResearcher,
	}}}}
}

// nonResearcherCoding builds a codeable concept without the researcher coding.
func nonResearcherCoding() []fhir_dto.CodeableConcept {
	return []fhir_dto.CodeableConcept{{Coding: []fhir_dto.Coding{{
		System: constvars.FhirPractitionerRoleSystemHL7,
		Code:   "clinician",
	}}}}
}

// TestLookup covers the not_found, not_researcher and researcher outcomes of
// the researcher email lookup, including normalization, active filtering,
// organization name resolution and the per-request organization cache.
func TestLookup(t *testing.T) {
	const (
		rawEmail   = "  Alice@Example.COM  "
		email      = "alice@example.com"
		userID     = "uid-123"
		pracID     = "prac-1"
		pracName   = "Dr. Alice"
		orgOneName = "Alpha Clinic"
	)

	practitioner := &fhir_dto.Practitioner{
		ID:   pracID,
		Name: []fhir_dto.HumanName{{Use: "official", Text: pracName}},
	}

	tests := []struct {
		name             string
		accounts         map[string]*Account
		byEmail          map[string][]fhir_dto.Practitioner
		roles            []fhir_dto.PractitionerRole
		organizations    map[string]*fhir_dto.Organization
		organizationErr  error
		wantStatus       string
		wantPractitioner string
		wantName         string
		wantAffiliations []Affiliation
		wantSearchCalls  []contracts.PractitionerRoleSearchParams
		wantOrgCalls     []string
	}{
		{
			name:             "not found when neither an account nor a Practitioner exists",
			wantStatus:       StatusNotFound,
			wantAffiliations: []Affiliation{},
		},
		{
			name:     "not a researcher when only an inactive researcher role exists",
			accounts: map[string]*Account{email: {ID: userID}},
			byEmail: map[string][]fhir_dto.Practitioner{
				email: {*practitioner},
			},
			roles: []fhir_dto.PractitionerRole{{
				ID:     "role-inactive",
				Active: false,
				Code:   researcherCoding(),
			}},
			wantStatus:       StatusNotResearcher,
			wantPractitioner: pracID,
			wantName:         pracName,
			wantAffiliations: []Affiliation{},
			wantSearchCalls: []contracts.PractitionerRoleSearchParams{{
				PractitionerID: pracID,
				Active:         boolPtr(true),
			}},
		},
		{
			name:     "not a researcher when only non-researcher roles exist",
			accounts: map[string]*Account{email: {ID: userID}},
			byEmail: map[string][]fhir_dto.Practitioner{
				email: {*practitioner},
			},
			roles: []fhir_dto.PractitionerRole{{
				ID:     "role-clinician",
				Active: true,
				Code:   nonResearcherCoding(),
			}},
			wantStatus:       StatusNotResearcher,
			wantPractitioner: pracID,
			wantName:         pracName,
			wantAffiliations: []Affiliation{},
			wantSearchCalls: []contracts.PractitionerRoleSearchParams{{
				PractitionerID: pracID,
				Active:         boolPtr(true),
			}},
		},
		{
			name:     "researcher when active researcher roles exist for a mixed-case email with whitespace",
			accounts: map[string]*Account{email: {ID: userID}},
			byEmail: map[string][]fhir_dto.Practitioner{
				email: {*practitioner},
			},
			roles: []fhir_dto.PractitionerRole{
				{
					ID:           "role-1",
					Active:       true,
					Organization: fhir_dto.Reference{Reference: "Organization/org-1"},
					Code:         researcherCoding(),
				},
				{
					ID:           "role-2",
					Active:       true,
					Organization: fhir_dto.Reference{Reference: "Organization/org-2"},
					Code:         researcherCoding(),
				},
				{
					ID:           "role-1-duplicate-organization",
					Active:       true,
					Organization: fhir_dto.Reference{Reference: "Organization/org-1"},
					Code:         researcherCoding(),
				},
				{
					ID:           "role-3",
					Active:       false,
					Organization: fhir_dto.Reference{Reference: "Organization/org-3"},
					Code:         researcherCoding(),
				},
				{
					ID:           "role-4",
					Active:       true,
					Organization: fhir_dto.Reference{Reference: "Organization/org-4"},
					Code:         nonResearcherCoding(),
				},
			},
			organizations: map[string]*fhir_dto.Organization{
				"org-1": {ID: "org-1", Name: orgOneName},
			},
			wantStatus:       StatusResearcher,
			wantPractitioner: pracID,
			wantName:         pracName,
			wantAffiliations: []Affiliation{
				{PractitionerRoleID: "role-1", OrganizationID: "org-1", OrganizationName: orgOneName},
				{PractitionerRoleID: "role-2", OrganizationID: "org-2", OrganizationName: ""},
				{PractitionerRoleID: "role-1-duplicate-organization", OrganizationID: "org-1", OrganizationName: orgOneName},
			},
			wantSearchCalls: []contracts.PractitionerRoleSearchParams{{
				PractitionerID: pracID,
				Active:         boolPtr(true),
			}},
			wantOrgCalls: []string{"org-1", "org-2"},
		},
		{
			name:     "researcher keeps an empty organization name when the lookup fails",
			accounts: map[string]*Account{email: {ID: userID}},
			byEmail: map[string][]fhir_dto.Practitioner{
				email: {*practitioner},
			},
			roles: []fhir_dto.PractitionerRole{{
				ID:           "role-1",
				Active:       true,
				Organization: fhir_dto.Reference{Reference: "Organization/org-1"},
				Code:         researcherCoding(),
			}},
			organizations:    map[string]*fhir_dto.Organization{},
			organizationErr:  assert.AnError,
			wantStatus:       StatusResearcher,
			wantPractitioner: pracID,
			wantName:         pracName,
			wantAffiliations: []Affiliation{
				{PractitionerRoleID: "role-1", OrganizationID: "org-1", OrganizationName: ""},
			},
			wantSearchCalls: []contracts.PractitionerRoleSearchParams{{
				PractitionerID: pracID,
				Active:         boolPtr(true),
			}},
			wantOrgCalls: []string{"org-1"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			identity := &fakeIdentity{accounts: tt.accounts}
			practitioners := &fakePractitionerFhirClient{byEmail: tt.byEmail}
			roles := &fakePractitionerRoleFhirClient{roles: tt.roles}
			organizations := &fakeOrganizationFhirClient{
				byID:    tt.organizations,
				byIDErr: tt.organizationErr,
			}
			uc := NewUsecase(Deps{
				Identity:      identity,
				Practitioners: practitioners,
				Roles:         roles,
				Organizations: organizations,
			})

			result, err := uc.Lookup(context.Background(), rawEmail)

			require.NoError(t, err)
			require.NotNil(t, result)
			assert.Equal(t, tt.wantStatus, result.Status)
			assert.Equal(t, tt.wantPractitioner, result.PractitionerID)
			assert.Equal(t, tt.wantName, result.Name)
			require.NotNil(t, result.Affiliations)
			assert.Equal(t, tt.wantAffiliations, result.Affiliations)
			assert.Equal(t, tt.wantSearchCalls, roles.searchCalls)
			assert.Equal(t, tt.wantOrgCalls, organizations.byIDCalls)
		})
	}
}

// boolPtr returns a pointer to value for search parameter literals.
func boolPtr(value bool) *bool {
	return &value
}
