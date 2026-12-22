package users

import (
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// TestEnsureResearcherPractitioner covers the create/reuse behavior of the
// researcher practitioner resolver.
func TestEnsureResearcherPractitioner(t *testing.T) {
	t.Run("creates practitioner with uid identifier and name", func(t *testing.T) {
		mockPrac := new(MockPractitionerFhirClient)
		uc := newTestUsecase(mockPrac, nil, nil)

		mockPrac.On("FindPractitionerByIdentifier", ctx(),
			constvars.FhirSupertokenSystemIdentifier, "st-123").Return([]fhir_dto.Practitioner{}, nil)
		mockPrac.On("FindPractitionerByEmail", ctx(), "doc@test.com").Return([]fhir_dto.Practitioner{}, nil)

		created := &fhir_dto.Practitioner{
			ID:           "prac-new",
			ResourceType: "Practitioner",
			Active:       true,
			Identifier: []fhir_dto.Identifier{
				{System: constvars.FhirSupertokenSystemIdentifier, Value: "st-123"},
			},
			Name: []fhir_dto.HumanName{{Use: "official", Text: "Dr. Jane"}},
		}
		mockPrac.On("CreatePractitioner", ctx(), mock.MatchedBy(func(p *fhir_dto.Practitioner) bool {
			return len(p.Identifier) == 1 &&
				p.Identifier[0].System == constvars.FhirSupertokenSystemIdentifier &&
				p.Identifier[0].Value == "st-123" &&
				len(p.Name) == 1 &&
				p.Name[0].Use == "official" &&
				p.Name[0].Text == "Dr. Jane"
		})).Return(created, nil)

		result, wasCreated, err := uc.ensureResearcherPractitioner(ctx(), "doc@test.com", "st-123", "Dr. Jane")

		require.NoError(t, err)
		require.NotNil(t, result)
		assert.True(t, wasCreated)
		assert.Equal(t, "prac-new", result.ID)
		mockPrac.AssertExpectations(t)
	})

	t.Run("reuses practitioner found by uid and keeps stored name", func(t *testing.T) {
		mockPrac := new(MockPractitionerFhirClient)
		uc := newTestUsecase(mockPrac, nil, nil)

		existing := []fhir_dto.Practitioner{{
			ID:           "prac-existing",
			ResourceType: "Practitioner",
			Identifier: []fhir_dto.Identifier{
				{System: constvars.FhirSupertokenSystemIdentifier, Value: "st-123"},
			},
			Name: []fhir_dto.HumanName{{Use: "official", Text: "Stored Name"}},
		}}
		mockPrac.On("FindPractitionerByIdentifier", ctx(),
			constvars.FhirSupertokenSystemIdentifier, "st-123").Return(existing, nil)

		result, wasCreated, err := uc.ensureResearcherPractitioner(ctx(), "doc@test.com", "st-123", "New Name")

		require.NoError(t, err)
		require.NotNil(t, result)
		assert.False(t, wasCreated)
		assert.Equal(t, "prac-existing", result.ID)
		assert.Equal(t, "Stored Name", result.FullName())
		mockPrac.AssertNotCalled(t, "FindPractitionerByEmail", mock.Anything, mock.Anything)
		mockPrac.AssertNotCalled(t, "UpdatePractitioner", mock.Anything, mock.Anything)
		mockPrac.AssertExpectations(t)
	})

	t.Run("reuses practitioner found by email and stamps uid identifier", func(t *testing.T) {
		mockPrac := new(MockPractitionerFhirClient)
		uc := newTestUsecase(mockPrac, nil, nil)

		existing := []fhir_dto.Practitioner{{
			ID:           "prac-legacy",
			ResourceType: "Practitioner",
			Identifier:   []fhir_dto.Identifier{},
			Name:         []fhir_dto.HumanName{{Use: "official", Text: "Stored Name"}},
		}}
		mockPrac.On("FindPractitionerByIdentifier", ctx(),
			constvars.FhirSupertokenSystemIdentifier, "st-123").Return([]fhir_dto.Practitioner{}, nil)
		mockPrac.On("FindPractitionerByEmail", ctx(), "doc@test.com").Return(existing, nil)

		updated := &fhir_dto.Practitioner{
			ID:           "prac-legacy",
			ResourceType: "Practitioner",
			Identifier: []fhir_dto.Identifier{
				{System: constvars.FhirSupertokenSystemIdentifier, Value: "st-123"},
			},
			Name: existing[0].Name,
		}
		mockPrac.On("UpdatePractitioner", ctx(), mock.MatchedBy(func(p *fhir_dto.Practitioner) bool {
			return len(p.Identifier) == 1 &&
				p.Identifier[0].System == constvars.FhirSupertokenSystemIdentifier &&
				p.Identifier[0].Value == "st-123" &&
				len(p.Name) == 1 &&
				p.Name[0].Text == "Stored Name"
		})).Return(updated, nil)

		result, wasCreated, err := uc.ensureResearcherPractitioner(ctx(), "doc@test.com", "st-123", "New Name")

		require.NoError(t, err)
		require.NotNil(t, result)
		assert.False(t, wasCreated)
		assert.Equal(t, "prac-legacy", result.ID)
		assert.Equal(t, "Stored Name", result.FullName())
		assert.Len(t, result.Identifier, 1)
		assert.Equal(t, "st-123", result.Identifier[0].Value)
		mockPrac.AssertExpectations(t)
	})
}
