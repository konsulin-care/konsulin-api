package researchers

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// validCreateInput builds a well-formed organization-create entry.
// Parameters: key is the client key; index keeps names distinct.
// Returns the entry.
func validCreateInput(key string, index int) OrganizationCreateInput {
	return OrganizationCreateInput{
		Key:     key,
		Name:    fmt.Sprintf("University %d", index),
		City:    "Jakarta",
		Country: "ID",
	}
}

// TestValidateOrganizationCreatesBatchCap rejects a batch larger than 20
// before any FHIR write can happen.
func TestValidateOrganizationCreatesBatchCap(t *testing.T) {
	inputs := make([]OrganizationCreateInput, maxOrganizationBatchSize+1)
	for index := range inputs {
		inputs[index] = validCreateInput(fmt.Sprintf("key-%d", index), index)
	}

	err := ValidateOrganizationCreates(inputs)
	assertBadRequest(t, err)
}

// TestValidateOrganizationCreatesRejectsInvalidEntries covers the per-entry
// rules: unique non-empty key, non-empty name and a well-formed optional ROR
// suffix.
func TestValidateOrganizationCreatesRejectsInvalidEntries(t *testing.T) {
	cases := []struct {
		name   string
		inputs []OrganizationCreateInput
	}{
		{
			name: "duplicate key",
			inputs: []OrganizationCreateInput{
				validCreateInput("same-key", 1),
				validCreateInput("same-key", 2),
			},
		},
		{
			name:   "empty name",
			inputs: []OrganizationCreateInput{{Key: "key-1", Name: "  "}},
		},
		{
			name:   "malformed rorId",
			inputs: []OrganizationCreateInput{{Key: "key-1", Name: "University", RorID: "too-short"}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateOrganizationCreates(tc.inputs)
			assertBadRequest(t, err)
		})
	}
}

// TestValidateOrganizationCreatesAcceptsValidBatch pins the happy path,
// including a mixed ROR and user-added batch at the cap.
func TestValidateOrganizationCreatesAcceptsValidBatch(t *testing.T) {
	inputs := make([]OrganizationCreateInput, 0, maxOrganizationBatchSize)
	inputs = append(inputs, OrganizationCreateInput{
		Key:   "ror:02mhbdp94",
		RorID: "02MHBDp94",
		Name:  "Example University",
	})
	for index := 1; index < maxOrganizationBatchSize; index++ {
		inputs = append(inputs, validCreateInput(fmt.Sprintf("key-%d", index), index))
	}

	require.NoError(t, ValidateOrganizationCreates(inputs))
}
