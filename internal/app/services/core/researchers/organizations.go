package researchers

import (
	"context"
	"strings"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
)

// Error message fragments returned when an organization cannot be resolved.
const (
	msgOrganizationNotFound = "organization not found"
	devOrganizationNotFound = "RESEARCHER_ORGANIZATION_NOT_FOUND"
)

// ResolvedOrganization is one organization a researcher is affiliated with,
// reduced to the fields the caller needs.
type ResolvedOrganization struct {
	ID   string
	Name string
}

// resolveOrganizations resolves every organization entry of an invite request
// before any SuperTokens or FHIR write happens. An empty list resolves to the
// platform Organization/archetype without ever creating it.
// Parameters: ctx bounds the FHIR calls, inputs is the validated list of
// organization entries supplied by the caller.
// Returns the de-duplicated organizations in request order; the first failure
// aborts the resolution and creates nothing for later entries.
func (uc *Usecase) resolveOrganizations(ctx context.Context, inputs []OrganizationInput) ([]ResolvedOrganization, error) {
	if len(inputs) == 0 {
		return []ResolvedOrganization{uc.resolveDefaultOrganization(ctx)}, nil
	}
	resolved := make([]ResolvedOrganization, 0, len(inputs))
	seen := make(map[string]struct{}, len(inputs))
	for _, input := range inputs {
		organization, err := uc.resolveOrganization(ctx, input)
		if err != nil {
			return nil, err
		}
		if _, ok := seen[organization.ID]; ok {
			continue
		}
		seen[organization.ID] = struct{}{}
		resolved = append(resolved, ResolvedOrganization{ID: organization.ID, Name: organization.Name})
	}
	return resolved, nil
}

// resolveDefaultOrganization looks up the platform Organization/archetype so
// the caller can report its name.
// Parameters: ctx bounds the FHIR call.
// Returns the archetype organization; a lookup failure or a missing resource
// is tolerated and only the known archetype id is reported.
func (uc *Usecase) resolveDefaultOrganization(ctx context.Context) ResolvedOrganization {
	defaultOrganization := ResolvedOrganization{ID: constvars.KonsulinOrganizationResourceID}
	organization, err := uc.Organizations.FindOrganizationByID(ctx, constvars.KonsulinOrganizationResourceID)
	if err != nil || organization == nil {
		return defaultOrganization
	}
	defaultOrganization.Name = organization.Name
	return defaultOrganization
}

// resolveOrganization resolves one validated organization entry: by id, by ROR
// identifier (find-or-create) or by name (create).
// Parameters: ctx bounds the FHIR calls, input is one validated entry.
// Returns the resolved Organization; an unknown id yields a 422 CustomError
// that names nothing sensitive.
func (uc *Usecase) resolveOrganization(ctx context.Context, input OrganizationInput) (*fhir_dto.Organization, error) {
	if id := strings.TrimSpace(input.ID); id != "" {
		return uc.findOrganizationByID(ctx, id)
	}
	if strings.TrimSpace(input.RorID) != "" {
		return uc.findOrCreateROR(ctx, input)
	}
	return uc.Organizations.Create(ctx, newNameOnlyOrganization(input))
}

// findOrganizationByID looks up an existing Organization by id.
// Parameters: ctx bounds the FHIR call, id is the trimmed organization id.
// Returns the Organization, or a 422 CustomError when the lookup fails or
// finds nothing.
func (uc *Usecase) findOrganizationByID(ctx context.Context, id string) (*fhir_dto.Organization, error) {
	organization, err := uc.Organizations.FindOrganizationByID(ctx, id)
	if err != nil || organization == nil {
		return nil, exceptions.BuildNewCustomError(
			err,
			constvars.StatusUnprocessableEntity,
			msgOrganizationNotFound,
			devOrganizationNotFound,
		)
	}
	return organization, nil
}

// newNameOnlyOrganization builds the FHIR Organization payload for a new
// name-only entry, reusing the ROR builder so the address and website mapping
// lives in exactly one place.
// Parameters: input holds the name, city, country and website of the
// organization.
// Returns the active Organization ready to be created, without identifiers.
func newNameOnlyOrganization(input OrganizationInput) fhir_dto.Organization {
	organization := newRorOrganization("", input)
	organization.Identifier = nil
	return organization
}
