package researchers

import (
	"fmt"
	"strings"

	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
)

// maxOrganizationBatchSize caps one study-party organization create request so
// a single call cannot fan out into an unbounded number of FHIR writes.
const maxOrganizationBatchSize = 20

// Error message fragments used when validating organization create entries.
const (
	msgCreateBatchTooLarge = "organizations must contain at most %d entries"
	msgCreateEntry         = "organization entry %d"
	msgCreateKeyRequired   = "requires a non-empty key"
	msgCreateDuplicateKey  = "duplicates key %q"
	msgCreateNameRequired  = "requires a non-empty name"
	msgCreateInvalidRorID  = "rorId must be a 9-character lowercase alphanumeric suffix"
)

// OrganizationCreateInput is one client-keyed organization the research study
// form wants stored before referencing it. The Key is an opaque client id
// echoed back in the resolved map.
type OrganizationCreateInput struct {
	Key     string   `json:"key"`
	RorID   string   `json:"rorId,omitempty"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases,omitempty"`
	City    string   `json:"city,omitempty"`
	Country string   `json:"country,omitempty"`
	Website string   `json:"website,omitempty"`
}

// ValidateOrganizationCreates validates every entry of a study-party
// organization create request before any FHIR write happens.
// Parameters: inputs is the batch supplied by the caller.
// Returns a 400 CustomError naming the first invalid entry, or nil when the
// batch is well formed.
func ValidateOrganizationCreates(inputs []OrganizationCreateInput) error {
	if len(inputs) > maxOrganizationBatchSize {
		return exceptions.ErrInputValidation(fmt.Errorf(msgCreateBatchTooLarge, maxOrganizationBatchSize))
	}

	seenKeys := make(map[string]struct{}, len(inputs))
	for index, input := range inputs {
		key := strings.TrimSpace(input.Key)
		if key == "" {
			return createEntryError(index, msgCreateKeyRequired)
		}
		if _, ok := seenKeys[key]; ok {
			return createEntryError(index, fmt.Sprintf(msgCreateDuplicateKey, key))
		}
		seenKeys[key] = struct{}{}

		if strings.TrimSpace(input.Name) == "" {
			return createEntryError(index, msgCreateNameRequired)
		}
		if rorID := normalizeRorID(input.RorID); rorID != "" && !rorIDSuffixPattern.MatchString(rorID) {
			return createEntryError(index, msgCreateInvalidRorID)
		}
	}
	return nil
}

// createEntryError builds the 400 CustomError for one invalid entry.
// Parameters: index is the zero-based entry position; message is the failure.
// Returns the validation error.
func createEntryError(index int, message string) error {
	return exceptions.ErrInputValidation(fmt.Errorf("%s %s", fmt.Sprintf(msgCreateEntry, index), message))
}
