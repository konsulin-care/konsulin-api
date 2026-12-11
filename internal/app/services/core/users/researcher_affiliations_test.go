package users

import (
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// researcherRole builds a researcher PractitionerRole for the given id and
// organization.
func researcherRole(roleID, organizationID string) fhir_dto.PractitionerRole {
	role := fhir_dto.PractitionerRole{
		ID:           roleID,
		ResourceType: constvars.ResourcePractitionerRole,
		Active:       true,
		Practitioner: fhir_dto.Reference{Reference: "Practitioner/prac-1"},
		Code: []fhir_dto.CodeableConcept{{
			Coding: []fhir_dto.Coding{{
				System:  constvars.FhirPractitionerRoleSystemHL7,
				Code:    constvars.FhirPractitionerRoleCodeResearcher,
				Display: constvars.FhirPractitionerRoleDisplayResearcher,
			}},
		}},
	}
	if organizationID != "" {
		role.Organization = fhir_dto.Reference{Reference: "Organization/" + organizationID}
	}
	return role
}

// researcherRoleForOrg matches a researcher role create request for the given
// organization id.
func researcherRoleForOrg(organizationID string) any {
	return mock.MatchedBy(func(r *fhir_dto.PractitionerRole) bool {
		return r.Active &&
			r.Organization.Reference == "Organization/"+organizationID &&
			roleHasCoding(*r, constvars.FhirPractitionerRoleSystemHL7, constvars.FhirPractitionerRoleCodeResearcher)
	})
}

// TestEnsureResearcherAffiliations covers the organization-to-role mapping and
// practitioner create/reuse behavior of the affiliation initializer.
func TestEnsureResearcherAffiliations(t *testing.T) {
	t.Run("creates one active researcher role per organization id", func(t *testing.T) {
		mockPrac := new(MockPractitionerFhirClient)
		mockRole := new(MockPractitionerRoleFhirClient)
		uc := newTestUsecase(mockPrac, nil, mockRole)

		mockPrac.On("FindPractitionerByIdentifier", ctx(),
			constvars.FhirSupertokenSystemIdentifier, "st-1").Return([]fhir_dto.Practitioner{}, nil)
		mockPrac.On("FindPractitionerByEmail", ctx(), "doc@test.com").Return([]fhir_dto.Practitioner{}, nil)
		mockPrac.On("CreatePractitioner", ctx(), mock.Anything).Return(&fhir_dto.Practitioner{
			ID:   "prac-1",
			Name: []fhir_dto.HumanName{{Use: "official", Text: "Dr. Jane"}},
		}, nil)

		for organizationID, roleID := range map[string]string{"org-1": "role-1", "org-2": "role-2"} {
			orgID, newRoleID := organizationID, roleID
			mockRole.On("Search", ctx(), contracts.PractitionerRoleSearchParams{
				PractitionerID: "prac-1",
				OrganizationID: orgID,
				Code:           constvars.FhirPractitionerRoleSystemHL7 + "|" + constvars.FhirPractitionerRoleCodeResearcher,
			}).Return([]fhir_dto.PractitionerRole{}, nil).Once()
			created := researcherRole(newRoleID, orgID)
			mockRole.On("CreatePractitionerRole", ctx(), researcherRoleForOrg(orgID)).Return(&created, nil).Once()
		}

		result, err := uc.EnsureResearcherAffiliations(ctx(), contracts.ResearcherAffiliationInput{
			Email:            "doc@test.com",
			SuperTokenUserID: "st-1",
			Name:             "Dr. Jane",
			OrganizationIDs:  []string{"org-1", "org-2"},
		})

		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, "prac-1", result.PractitionerID)
		assert.True(t, result.PractitionerCreated)
		assert.ElementsMatch(t, []contracts.ResearcherAffiliation{
			{PractitionerRoleID: "role-1", OrganizationID: "org-1"},
			{PractitionerRoleID: "role-2", OrganizationID: "org-2"},
		}, result.Affiliations)
		mockPrac.AssertExpectations(t)
		mockRole.AssertExpectations(t)
	})

	t.Run("reuses the existing researcher role for a covered organization", func(t *testing.T) {
		mockPrac := new(MockPractitionerFhirClient)
		mockRole := new(MockPractitionerRoleFhirClient)
		uc := newTestUsecase(mockPrac, nil, mockRole)

		mockPrac.On("FindPractitionerByIdentifier", ctx(),
			constvars.FhirSupertokenSystemIdentifier, "st-1").Return([]fhir_dto.Practitioner{{
			ID: "prac-1",
			Identifier: []fhir_dto.Identifier{
				{System: constvars.FhirSupertokenSystemIdentifier, Value: "st-1"},
			},
			Name: []fhir_dto.HumanName{{Use: "official", Text: "Stored Name"}},
		}}, nil)

		mockRole.On("Search", ctx(), contracts.PractitionerRoleSearchParams{
			PractitionerID: "prac-1",
			OrganizationID: "org-1",
			Code:           constvars.FhirPractitionerRoleSystemHL7 + "|" + constvars.FhirPractitionerRoleCodeResearcher,
		}).Return([]fhir_dto.PractitionerRole{
			researcherRole("role-existing", "org-1"),
			researcherRole("role-other-org", "org-2"),
		}, nil)

		result, err := uc.EnsureResearcherAffiliations(ctx(), contracts.ResearcherAffiliationInput{
			Email:            "doc@test.com",
			SuperTokenUserID: "st-1",
			Name:             "New Name",
			OrganizationIDs:  []string{"org-1"},
		})

		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, []contracts.ResearcherAffiliation{
			{PractitionerRoleID: "role-existing", OrganizationID: "org-1"},
		}, result.Affiliations)
		mockRole.AssertNotCalled(t, "CreatePractitionerRole", mock.Anything, mock.Anything)
		mockRole.AssertExpectations(t)
	})

	t.Run("reports the given name for a new practitioner", func(t *testing.T) {
		mockPrac := new(MockPractitionerFhirClient)
		mockRole := new(MockPractitionerRoleFhirClient)
		uc := newTestUsecase(mockPrac, nil, mockRole)

		mockPrac.On("FindPractitionerByIdentifier", ctx(),
			constvars.FhirSupertokenSystemIdentifier, "st-new").Return([]fhir_dto.Practitioner{}, nil)
		mockPrac.On("FindPractitionerByEmail", ctx(), "new@test.com").Return([]fhir_dto.Practitioner{}, nil)
		mockPrac.On("CreatePractitioner", ctx(), mock.Anything).Return(&fhir_dto.Practitioner{
			ID:   "prac-new",
			Name: []fhir_dto.HumanName{{Use: "official", Text: "Dr. Given"}},
		}, nil)
		mockRole.On("Search", ctx(), mock.Anything).Return([]fhir_dto.PractitionerRole{}, nil)
		created := researcherRole("role-new", "org-1")
		mockRole.On("CreatePractitionerRole", ctx(), mock.Anything).Return(&created, nil)

		result, err := uc.EnsureResearcherAffiliations(ctx(), contracts.ResearcherAffiliationInput{
			Email:            "new@test.com",
			SuperTokenUserID: "st-new",
			Name:             "Dr. Given",
			OrganizationIDs:  []string{"org-1"},
		})

		require.NoError(t, err)
		require.NotNil(t, result)
		assert.True(t, result.PractitionerCreated)
		assert.Equal(t, "Dr. Given", result.Name)
	})

	t.Run("reports the stored full name for an existing practitioner", func(t *testing.T) {
		mockPrac := new(MockPractitionerFhirClient)
		mockRole := new(MockPractitionerRoleFhirClient)
		uc := newTestUsecase(mockPrac, nil, mockRole)

		mockPrac.On("FindPractitionerByIdentifier", ctx(),
			constvars.FhirSupertokenSystemIdentifier, "st-old").Return([]fhir_dto.Practitioner{{
			ID: "prac-old",
			Identifier: []fhir_dto.Identifier{
				{System: constvars.FhirSupertokenSystemIdentifier, Value: "st-old"},
			},
			Name: []fhir_dto.HumanName{{Use: "official", Text: "Stored Name"}},
		}}, nil)
		mockRole.On("Search", ctx(), mock.Anything).Return([]fhir_dto.PractitionerRole{
			researcherRole("role-old", "org-1"),
		}, nil)

		result, err := uc.EnsureResearcherAffiliations(ctx(), contracts.ResearcherAffiliationInput{
			Email:            "old@test.com",
			SuperTokenUserID: "st-old",
			Name:             "Ignored Name",
			OrganizationIDs:  []string{"org-1"},
		})

		require.NoError(t, err)
		require.NotNil(t, result)
		assert.False(t, result.PractitionerCreated)
		assert.Equal(t, "Stored Name", result.Name)
	})

	t.Run("rejects an empty organization list", func(t *testing.T) {
		mockPrac := new(MockPractitionerFhirClient)
		mockRole := new(MockPractitionerRoleFhirClient)
		uc := newTestUsecase(mockPrac, nil, mockRole)

		_, err := uc.EnsureResearcherAffiliations(ctx(), contracts.ResearcherAffiliationInput{
			Email:            "doc@test.com",
			SuperTokenUserID: "st-1",
			Name:             "Dr. Jane",
		})

		require.Error(t, err)
		var customErr *exceptions.CustomError
		require.ErrorAs(t, err, &customErr)
		mockPrac.AssertNotCalled(t, "CreatePractitioner", mock.Anything, mock.Anything)
		mockRole.AssertNotCalled(t, "CreatePractitionerRole", mock.Anything, mock.Anything)
	})

	t.Run("constructor returns a fresh use case", func(t *testing.T) {
		first := NewResearcherAffiliations(UserFHIRInitializerDeps{})
		second := NewResearcherAffiliations(UserFHIRInitializerDeps{})

		require.NotNil(t, first)
		require.NotNil(t, second)
		assert.NotSame(t, first, second)
	})
}
