package contracts

import "context"

// ResearcherAffiliationInput is the input for ensuring the FHIR affiliations of
// a collaborating researcher.
type ResearcherAffiliationInput struct {
	// Email is the researcher's email address (already normalized by the caller).
	Email string
	// SuperTokenUserID is the SuperTokens user id owning the Practitioner.
	SuperTokenUserID string
	// Name is the display name applied only when a Practitioner is created.
	Name string
	// OrganizationIDs are the FHIR Organization ids the researcher collaborates
	// with. An empty list is rejected.
	OrganizationIDs []string
}

// ResearcherAffiliation is one active researcher PractitionerRole and the
// organization it links the researcher to.
type ResearcherAffiliation struct {
	// PractitionerRoleID is the FHIR PractitionerRole id.
	PractitionerRoleID string
	// OrganizationID is the FHIR Organization id linked by the role.
	OrganizationID string
}

// ResearcherAffiliationOutput is the outcome of ensuring a researcher's
// affiliations.
type ResearcherAffiliationOutput struct {
	// PractitionerID is the FHIR Practitioner id of the researcher.
	PractitionerID string
	// Name is the practitioner name: the given name for a new practitioner,
	// otherwise the stored full name.
	Name string
	// PractitionerCreated reports whether a new Practitioner was created.
	PractitionerCreated bool
	// Affiliations lists the active researcher roles, one per organization.
	Affiliations []ResearcherAffiliation
}

// ResearcherAffiliationInitializer ensures a researcher Practitioner exists and
// holds one active researcher PractitionerRole per requested organization.
type ResearcherAffiliationInitializer interface {
	// EnsureResearcherAffiliations resolves or creates the researcher
	// Practitioner and one active researcher PractitionerRole per organization.
	// Parameters: ctx bounds the FHIR calls, input carries the researcher
	// identity and the organization ids.
	// Returns the practitioner id/name, whether it was created, and the
	// resulting affiliations; an error otherwise.
	EnsureResearcherAffiliations(ctx context.Context, input ResearcherAffiliationInput) (*ResearcherAffiliationOutput, error)
}
