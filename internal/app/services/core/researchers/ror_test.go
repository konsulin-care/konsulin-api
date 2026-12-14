package researchers

import (
	"context"
	"sync"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFindOrCreateROR pins the deterministic ROR identity: an existing
// organization is returned untouched, while a missing ROR id is upserted under
// Organization/ror-<rorid> through the Update/PUT path (never POST).
func TestFindOrCreateROR(t *testing.T) {
	const rorID = "02mhbdp94"
	deterministicID := rorOrganizationID(rorID)

	tests := []struct {
		name           string
		input          OrganizationInput
		existing       []fhir_dto.Organization
		searchErr      error
		wantErr        bool
		wantID         string
		wantUpdateCall int
		wantUpserted   *fhir_dto.Organization
	}{
		{
			name:     "returns the existing organization found by the ROR identifier without writing",
			input:    OrganizationInput{RorID: rorID, Name: "Example University"},
			existing: []fhir_dto.Organization{{ID: "org-existing", Name: "Stored University"}},
			wantID:   "org-existing",
		},
		{
			name: "upserts the organization under the deterministic ROR id with the server-built fields when none exists",
			input: OrganizationInput{
				RorID:   " 02MHBDp94 ",
				Name:    "Example University",
				Aliases: []string{"Example U", "  ", "Univ Example"},
				City:    "Jakarta",
				Country: "ID",
				Website: "https://example.ac.id",
			},
			wantID:         deterministicID,
			wantUpdateCall: 1,
			wantUpserted: &fhir_dto.Organization{
				ResourceType: constvars.ResourceOrganization,
				ID:           deterministicID,
				Active:       true,
				Identifier:   []fhir_dto.Identifier{{System: rorIdentifierSystem, Value: rorID}},
				Name:         "Example University",
				Alias:        []string{"Example U", "Univ Example"},
				Address:      []fhir_dto.Address{{City: "Jakarta", Country: "ID"}},
				Telecom: []fhir_dto.ContactPoint{{
					System: fhir_dto.ContactPointSystemURL,
					Value:  "https://example.ac.id",
					Use:    "work",
				}},
			},
		},
		{
			name:      "propagates a search error and writes nothing",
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
				assert.Empty(t, organizations.updateCalls)
				assert.Empty(t, organizations.createCalls)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, tt.wantID, got.ID)
			assert.Len(t, organizations.updateCalls, tt.wantUpdateCall)
			assert.Empty(t, organizations.createCalls, "ROR organizations must never be POST-created")
			if tt.wantUpserted != nil {
				assert.Equal(t, *tt.wantUpserted, organizations.updateCalls[0])
			}
		})
	}
}

// TestFindOrCreateRORConcurrentConverges proves cross-caller idempotency: two
// independent use cases sharing one organization store both resolve to the same
// deterministic id even when they race through the search-then-upsert window.
func TestFindOrCreateRORConcurrentConverges(t *testing.T) {
	const rorID = "02mhbdp94"
	const callers = 8

	organizations := &fakeOrganizationFhirClient{
		byIdentifier: map[string][]fhir_dto.Organization{},
		byID:         map[string]*fhir_dto.Organization{},
	}
	input := OrganizationInput{RorID: rorID, Name: "Example University", Aliases: []string{"Example U"}}

	start := make(chan struct{})
	ids := make([]string, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			uc := NewUsecase(Deps{Organizations: organizations})
			org, err := uc.findOrCreateROR(context.Background(), input)
			errs[index] = err
			if org != nil {
				ids[index] = org.ID
			}
		}(i)
	}
	close(start)
	wg.Wait()

	wantID := rorOrganizationID(rorID)
	for index, err := range errs {
		require.NoError(t, err, "caller %d", index)
		assert.Equal(t, wantID, ids[index], "caller %d", index)
	}
	organizations.mu.Lock()
	defer organizations.mu.Unlock()
	assert.Len(t, organizations.byID, 1, "the shared store must hold exactly one organization")
	assert.Contains(t, organizations.byID, wantID)
}
