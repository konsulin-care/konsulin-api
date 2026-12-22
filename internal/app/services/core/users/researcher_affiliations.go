package users

import (
	"context"
	"errors"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
)

// NewResearcherAffiliations builds a non-singleton use case that ensures a
// researcher Practitioner and its active researcher PractitionerRoles.
// Parameters: deps bundles the FHIR clients and logger the use case needs.
// Returns the affiliation initializer backed by a fresh use case instance.
func NewResearcherAffiliations(deps UserFHIRInitializerDeps) contracts.ResearcherAffiliationInitializer {
	return &userUsecase{
		UserFHIRInitializerDeps: deps,
		Log:                     deps.Logger,
	}
}

// EnsureResearcherAffiliations resolves or creates the researcher Practitioner
// and then one active researcher PractitionerRole per organization id.
// Parameters: ctx bounds the FHIR calls, input carries the normalized email,
// the SuperTokens user id, the optional display name (used only on create) and
// the organization ids (a non-empty list is required).
// Returns the practitioner id and name, whether the practitioner was created,
// and the resulting affiliations; an error otherwise.
func (uc *userUsecase) EnsureResearcherAffiliations(ctx context.Context, input contracts.ResearcherAffiliationInput) (*contracts.ResearcherAffiliationOutput, error) {
	if len(input.OrganizationIDs) == 0 {
		return nil, exceptions.ErrInputValidation(errors.New("organizationIDs must not be empty"))
	}

	practitioner, created, err := uc.ensureResearcherPractitioner(ctx, input.Email, input.SuperTokenUserID, input.Name)
	if err != nil {
		return nil, err
	}

	affiliations := make([]contracts.ResearcherAffiliation, 0, len(input.OrganizationIDs))
	for _, organizationID := range input.OrganizationIDs {
		role, roleErr := uc.createPractitionerRoleIfNotExists(ctx, practitioner.ID, organizationID,
			constvars.FhirPractitionerRoleSystemHL7,
			constvars.FhirPractitionerRoleCodeResearcher,
			constvars.FhirPractitionerRoleDisplayResearcher)
		if roleErr != nil {
			return nil, roleErr
		}
		affiliations = append(affiliations, contracts.ResearcherAffiliation{
			PractitionerRoleID: role.ID,
			OrganizationID:     organizationID,
		})
	}

	// A newly created practitioner reports the given name; an existing one keeps
	// its stored full name (the requested name never overwrites it).
	name := input.Name
	if !created {
		name = practitioner.FullName()
	}

	return &contracts.ResearcherAffiliationOutput{
		PractitionerID:      practitioner.ID,
		Name:                name,
		PractitionerCreated: created,
		Affiliations:        affiliations,
	}, nil
}
