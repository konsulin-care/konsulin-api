package researchers

import (
	"context"

	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"

	"go.uber.org/zap"
)

// OrganizationCreateResult is the raw JSON body returned by the study-party
// organization create endpoint. Resolved maps every client key to the FHIR
// Organization id that key now references.
type OrganizationCreateResult struct {
	Resolved map[string]string `json:"resolved"`
}

// CreateOrganizations stores the organizations a research study form wants to
// reference. A ROR entry is resolved through the deterministic
// Organization/ror-<rorid> upsert, so independent callers converge on one
// resource; an entry without a rorId is always POST-created with a fresh
// server-assigned id.
// Parameters: ctx bounds the FHIR calls, inputs is the client-keyed batch.
// Returns the key->id resolved map, or the first validation/FHIR error.
func (uc *Usecase) CreateOrganizations(ctx context.Context, inputs []OrganizationCreateInput) (*OrganizationCreateResult, error) {
	if err := ValidateOrganizationCreates(inputs); err != nil {
		return nil, err
	}

	resolved := make(map[string]string, len(inputs))
	for _, input := range inputs {
		organization, err := uc.createOrganization(ctx, input)
		if err != nil {
			return nil, err
		}
		resolved[input.Key] = organization.ID
		uc.Log.Info("study party organization resolved",
			zap.String("key", input.Key),
			zap.String("organizationId", organization.ID),
		)
	}
	return &OrganizationCreateResult{Resolved: resolved}, nil
}

// createOrganization resolves one create entry: ROR ids go through the
// deterministic find-or-upsert path, everything else is always created.
// Parameters: ctx bounds the FHIR calls, input is one validated entry.
// Returns the resolved Organization or the FHIR error.
func (uc *Usecase) createOrganization(ctx context.Context, input OrganizationCreateInput) (*fhir_dto.Organization, error) {
	organizationInput := OrganizationInput{
		RorID:   input.RorID,
		Name:    input.Name,
		Aliases: input.Aliases,
		City:    input.City,
		Country: input.Country,
		Website: input.Website,
	}
	if normalizeRorID(input.RorID) != "" {
		return uc.findOrCreateROR(ctx, organizationInput)
	}
	return uc.Organizations.Create(ctx, newNameOnlyOrganization(organizationInput))
}
