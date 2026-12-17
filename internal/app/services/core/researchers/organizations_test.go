package researchers

import (
	"context"
	"errors"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveOrganizations(t *testing.T) {
	const (
		existingID = "org-existing"
		createdID  = "org-created"
		rorID      = "02mhbdp94"
	)

	tests := []struct {
		name         string
		inputs       []OrganizationInput
		byID         map[string]*fhir_dto.Organization
		byIdentifier map[string][]fhir_dto.Organization
		createdID    string
		wantResolved []ResolvedOrganization
		wantCreate   int
		wantCreated  *fhir_dto.Organization
		wantErr      bool
		wantStatus   int
		wantMessage  string
	}{
		{
			name:         "an empty list resolves Organization/archetype and performs no organization create",
			inputs:       nil,
			byID:         map[string]*fhir_dto.Organization{constvars.KonsulinOrganizationResourceID: {ID: constvars.KonsulinOrganizationResourceID, Name: "PT Teman Konsulin Sejawat"}},
			wantResolved: []ResolvedOrganization{{ID: constvars.KonsulinOrganizationResourceID, Name: "PT Teman Konsulin Sejawat"}},
		},
		{
			name:         "an empty list tolerates a failed archetype lookup and still reports the archetype id",
			inputs:       []OrganizationInput{},
			wantResolved: []ResolvedOrganization{{ID: constvars.KonsulinOrganizationResourceID}},
		},
		{
			name: "an unknown organization id returns a 422 error and creates nothing",
			inputs: []OrganizationInput{
				{ID: "org-missing"},
				{Name: "Never Created University"},
			},
			createdID:   createdID,
			wantErr:     true,
			wantStatus:  constvars.StatusUnprocessableEntity,
			wantMessage: msgOrganizationNotFound,
		},
		{
			name: "a mixed list resolves an id entry, a rorId entry and a name-only entry in order, creating only the name-only organization",
			inputs: []OrganizationInput{
				{ID: existingID},
				{RorID: rorID, Name: "ROR University"},
				{Name: "New University", City: "Jakarta", Country: "ID", Website: "https://new.ac.id"},
			},
			byID: map[string]*fhir_dto.Organization{
				existingID: {ID: existingID, Name: "Existing Clinic"},
			},
			byIdentifier: map[string][]fhir_dto.Organization{
				rorIdentifierSystem + "|" + rorID: {{ID: "org-ror", Name: "Stored ROR University"}},
			},
			createdID: createdID,
			wantResolved: []ResolvedOrganization{
				{ID: existingID, Name: "Existing Clinic"},
				{ID: "org-ror", Name: "Stored ROR University"},
				{ID: createdID, Name: "New University"},
			},
			wantCreate: 1,
			wantCreated: &fhir_dto.Organization{
				ResourceType: constvars.ResourceOrganization,
				Active:       true,
				ID:           createdID,
				Name:         "New University",
				Address:      []fhir_dto.Address{{City: "Jakarta", Country: "ID"}},
				Telecom: []fhir_dto.ContactPoint{{
					System: fhir_dto.ContactPointSystemURL,
					Value:  "https://new.ac.id",
					Use:    "work",
				}},
			},
		},
		{
			name: "duplicate resolved ids are collapsed keeping the first occurrence order",
			inputs: []OrganizationInput{
				{ID: existingID},
				{Name: "Duplicate University"},
				{ID: existingID},
			},
			byID: map[string]*fhir_dto.Organization{
				existingID: {ID: existingID, Name: "Existing Clinic"},
			},
			createdID: createdID,
			wantResolved: []ResolvedOrganization{
				{ID: existingID, Name: "Existing Clinic"},
				{ID: createdID, Name: "Duplicate University"},
			},
			wantCreate: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			organizations := &fakeOrganizationFhirClient{
				byID:         tt.byID,
				byIdentifier: tt.byIdentifier,
				createdID:    tt.createdID,
			}
			uc := NewUsecase(Deps{Organizations: organizations})

			got, err := uc.resolveOrganizations(context.Background(), tt.inputs)

			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, got)
				var customError *exceptions.CustomError
				require.True(t, errors.As(err, &customError))
				assert.Equal(t, tt.wantStatus, customError.StatusCode)
				assert.Equal(t, tt.wantMessage, customError.ClientMessage)
				assert.Empty(t, organizations.createCalls)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantResolved, got)
			assert.Len(t, organizations.createCalls, tt.wantCreate)
			if tt.wantCreated != nil {
				assert.Equal(t, *tt.wantCreated, organizations.createCalls[0])
			}
		})
	}
}
