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
// active Organization when no match exists. New organizations are stored under
// the deterministic id Organization/ror-<rorid> via the Update/PUT path (Blaze
// update-as-create), so independent callers converge on the same resource.
// Parameters: ctx bounds the FHIR calls, input carries the ROR id plus the
// optional name, aliases, city, country and website of the organization.
// Returns the existing or newly upserted Organization; a search error is
// returned unchanged and nothing is written.
func (uc *Usecase) findOrCreateROR(ctx context.Context, input OrganizationInput) (*fhir_dto.Organization, error) {
	rorID := normalizeRorID(input.RorID)
	organizations, err := uc.Organizations.FindByIdentifier(ctx, rorIdentifierSystem, rorID)
	if err != nil {
		return nil, err
	}
	if len(organizations) > 0 {
		return &organizations[0], nil
	}
	organization := newRorOrganization(rorID, input)
	organization.ID = rorOrganizationID(rorID)
	return uc.Organizations.Update(ctx, organization)
}

// rorOrganizationID builds the deterministic FHIR id for a ROR organization.
// Parameters: rorID is the normalized ROR id suffix.
// Returns the FHIR id, e.g. "ror-02mhbdp94".
func rorOrganizationID(rorID string) string {
	return "ror-" + rorID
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
// Returns the Organization ready to be upserted under its deterministic id.
func newRorOrganization(rorID string, input OrganizationInput) fhir_dto.Organization {
	organization := fhir_dto.Organization{
		ResourceType: constvars.ResourceOrganization,
		Active:       true,
		Identifier:   []fhir_dto.Identifier{{System: rorIdentifierSystem, Value: rorID}},
		Name:         strings.TrimSpace(input.Name),
		Alias:        normalizeAliases(input.Aliases),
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

// normalizeAliases trims every alias and drops the empty entries so the FHIR
// body carries only meaningful alternate names.
// Parameters: aliases are the raw client-supplied aliases.
// Returns the non-empty aliases in request order, or nil when none remain.
func normalizeAliases(aliases []string) []string {
	normalized := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		if trimmed := strings.TrimSpace(alias); trimmed != "" {
			normalized = append(normalized, trimmed)
		}
	}
	if len(normalized) == 0 {
		return nil
	}
	return normalized
}
