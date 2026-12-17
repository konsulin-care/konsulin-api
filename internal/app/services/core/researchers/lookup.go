package researchers

import (
	"context"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/konsulin-care/konsulin-api/internal/pkg/utils"
)

// Lookup resolves a researcher by email for the research study form.
// It normalizes the email, resolves the SuperTokens account and the FHIR
// Practitioner, then filters the Practitioner's active PractitionerRoles
// client-side for the HL7 researcher coding.
// Parameters: ctx bounds the calls, rawEmail is the untrusted email query
// parameter.
// Returns the lookup result with a non-nil affiliations slice, or an error
// when normalization or a lookup fails.
func (uc *Usecase) Lookup(ctx context.Context, rawEmail string) (*LookupResult, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return nil, err
	}

	account, practitioner, err := uc.resolvePractitioner(ctx, email)
	if err != nil {
		return nil, err
	}
	if account == nil && practitioner == nil {
		return &LookupResult{Status: StatusNotFound, Affiliations: []Affiliation{}}, nil
	}

	result := &LookupResult{Status: StatusNotResearcher, Affiliations: []Affiliation{}}
	if practitioner == nil {
		return result, nil
	}

	result.PractitionerID = practitioner.ID
	result.Name = practitioner.FullName()

	active := true
	roles, err := uc.Roles.Search(ctx, contracts.PractitionerRoleSearchParams{
		PractitionerID: practitioner.ID,
		Active:         &active,
	})
	if err != nil {
		return nil, err
	}

	cache := make(map[string]string)
	for _, role := range roles {
		if !role.Active || !hasResearcherCoding(role.Code) {
			continue
		}
		organizationID, idErr := practitionerRoleOrganizationID(role.Organization)
		if idErr != nil {
			organizationID = ""
		}
		result.Affiliations = append(result.Affiliations, Affiliation{
			PractitionerRoleID: role.ID,
			OrganizationID:     organizationID,
			OrganizationName:   uc.organizationName(ctx, cache, organizationID),
		})
	}
	if len(result.Affiliations) > 0 {
		result.Status = StatusResearcher
	}
	return result, nil
}

// hasResearcherCoding reports whether any codeable concept carries the HL7
// researcher coding.
// Parameters: codes are the role's codeable concepts.
// Returns true when the researcher coding is present.
func hasResearcherCoding(codes []fhir_dto.CodeableConcept) bool {
	for _, concept := range codes {
		for _, coding := range concept.Coding {
			if coding.System == constvars.FhirPractitionerRoleSystemHL7 &&
				coding.Code == constvars.FhirPractitionerRoleCodeResearcher {
				return true
			}
		}
	}
	return false
}

// practitionerRoleOrganizationID extracts the organization id from the role's
// organization reference.
// Parameters: reference is the PractitionerRole.organization reference.
// Returns the bare organization id, or an error when the reference is malformed.
func practitionerRoleOrganizationID(reference fhir_dto.Reference) (string, error) {
	return utils.ParseIDFromReference(reference)
}

// organizationName resolves an organization name through a per-request cache.
// A failed or empty lookup yields an empty name and never an error.
// Parameters: ctx bounds the call, cache holds already resolved names for the
// request, organizationID is the organization to resolve.
// Returns the organization name or an empty string.
func (uc *Usecase) organizationName(ctx context.Context, cache map[string]string, organizationID string) string {
	if organizationID == "" {
		return ""
	}
	if name, ok := cache[organizationID]; ok {
		return name
	}
	name := ""
	if organization, err := uc.Organizations.FindOrganizationByID(ctx, organizationID); err == nil && organization != nil {
		name = organization.Name
	}
	cache[organizationID] = name
	return name
}
