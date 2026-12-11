package researchers

import (
	"context"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFindOrCreateROR(t *testing.T) {
	const rorID = "02mhbdp94"

	tests := []struct {
		name           string
		input          OrganizationInput
		existing       []fhir_dto.Organization
		searchErr      error
		wantErr        bool
		wantID         string
		wantCreateCall int
		wantCreated    *fhir_dto.Organization
	}{
		{
			name:     "returns the existing organization found by the ROR identifier without creating one",
			input:    OrganizationInput{RorID: rorID, Name: "Example University"},
			existing: []fhir_dto.Organization{{ID: "org-existing", Name: "Stored University"}},
			wantID:   "org-existing",
		},
		{
			name: "creates an organization with the ROR identifier, name, city, country and website when none exists",
			input: OrganizationInput{
				RorID:   " 02MHBDp94 ",
				Name:    "Example University",
				City:    "Jakarta",
				Country: "ID",
				Website: "https://example.ac.id",
			},
			wantCreateCall: 1,
			wantCreated: &fhir_dto.Organization{
				ResourceType: constvars.ResourceOrganization,
				Active:       true,
				Identifier:   []fhir_dto.Identifier{{System: rorIdentifierSystem, Value: rorID}},
				Name:         "Example University",
				Address:      []fhir_dto.Address{{City: "Jakarta", Country: "ID"}},
				Telecom: []fhir_dto.ContactPoint{{
					System: fhir_dto.ContactPointSystemURL,
					Value:  "https://example.ac.id",
					Use:    "work",
				}},
			},
		},
		{
			name:      "propagates a search error and creates nothing",
			input:     OrganizationInput{RorID: rorID, Name: "Example University"},
			searchErr: assert.AnError,
			wantErr:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			organizations := &fakeOrganizationFhirClient{
				byIdentifier:  map[string][]fhir_dto.Organization{},
				identifierErr: tt.searchErr,
			}
			if tt.existing != nil {
				organizations.byIdentifier[rorIdentifierSystem+"|"+normalizeRorID(tt.input.RorID)] = tt.existing
			}
			uc := NewUsecase(Deps{Organizations: organizations})

			got, err := uc.findOrCreateROR(context.Background(), tt.input)

			assert.Equal(t, []identifierOrgLookup{{
				System: rorIdentifierSystem,
				Value:  normalizeRorID(tt.input.RorID),
			}}, organizations.identifierCalls)
			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, got)
				assert.Empty(t, organizations.createCalls)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Len(t, organizations.createCalls, tt.wantCreateCall)
			if tt.wantID != "" {
				assert.Equal(t, tt.wantID, got.ID)
			}
			if tt.wantCreated != nil {
				assert.Equal(t, *tt.wantCreated, organizations.createCalls[0])
			}
		})
	}
}
