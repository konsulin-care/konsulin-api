package researchers

import (
	"context"
	"strings"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
)

// rorIdentifierSystem is the FHIR identifier system that carries a Research
// Organization Registry (ROR) id.
const rorIdentifierSystem = "https://ror.org"

// findOrCreateROR resolves an Organization by its ROR identifier, creating an
// active Organization when no match exists.
// Parameters: ctx bounds the FHIR calls, input carries the ROR id plus the
// optional name, city, country and website of the organization.
// Returns the existing or newly created Organization; a search error is
// returned unchanged and nothing is created.
func (uc *Usecase) findOrCreateROR(ctx context.Context, input OrganizationInput) (*fhir_dto.Organization, error) {
	rorID := normalizeRorID(input.RorID)
	organizations, err := uc.Organizations.FindByIdentifier(ctx, rorIdentifierSystem, rorID)
	if err != nil {
		return nil, err
	}
	if len(organizations) > 0 {
		return &organizations[0], nil
	}
	return uc.Organizations.Create(ctx, newRorOrganization(rorID, input))
}

// normalizeRorID trims surrounding whitespace and lowercases the ROR id suffix.
// Parameters: value is the raw ROR id from the invite request.
// Returns the normalized suffix.
func normalizeRorID(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

// newRorOrganization builds the FHIR Organization payload for a new ROR entry.
// Parameters: rorID is the normalized ROR id suffix, input holds the optional
// descriptive fields.
// Returns the Organization ready to be created.
func newRorOrganization(rorID string, input OrganizationInput) fhir_dto.Organization {
	organization := fhir_dto.Organization{
		ResourceType: constvars.ResourceOrganization,
		Active:       true,
		Identifier:   []fhir_dto.Identifier{{System: rorIdentifierSystem, Value: rorID}},
		Name:         strings.TrimSpace(input.Name),
	}
	if city, country := strings.TrimSpace(input.City), strings.TrimSpace(input.Country); city != "" || country != "" {
		organization.Address = []fhir_dto.Address{{City: city, Country: country}}
	}
	if website := strings.TrimSpace(input.Website); website != "" {
		organization.Telecom = []fhir_dto.ContactPoint{{
			System: fhir_dto.ContactPointSystemURL,
			Value:  website,
			Use:    "work",
		}}
	}
	return organization
}
