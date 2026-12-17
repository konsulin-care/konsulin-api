package researchers

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
)

// rorIDSuffixRegex matches the nine-character lowercase ROR id suffix that
// follows the "https://ror.org/" prefix.
const rorIDSuffixRegex = `^[0-9a-z]{9}$`

// Error message fragments used when building input validation errors.
const (
	msgInvalidEmail      = "invalid email"
	msgOrganizationInput = "organization entry %d"
	msgMissingIdentity   = "requires an id, a rorId with a name, or a name"
	msgInvalidRorID      = "rorId must be a 9-character lowercase alphanumeric suffix"
)

var (
	// rorIDSuffixPattern validates the ROR id suffix after normalization.
	rorIDSuffixPattern = regexp.MustCompile(rorIDSuffixRegex)
	// emailPattern validates a normalized email address.
	emailPattern = regexp.MustCompile(constvars.RegexEmail)
)

// OrganizationInput is one organization a researcher is affiliated with on
// invite. An entry either references an existing organization by id, by ROR
// id, or describes a new organization by name.
type OrganizationInput struct {
	ID      string   `json:"id,omitempty"`
	RorID   string   `json:"rorId,omitempty"`
	Name    string   `json:"name,omitempty"`
	Aliases []string `json:"aliases,omitempty"`
	City    string   `json:"city,omitempty"`
	Country string   `json:"country,omitempty"`
	Website string   `json:"website,omitempty"`
}

// NormalizeEmail trims surrounding whitespace and lowercases the email, then
// checks it against the shared email pattern.
// Parameters: raw is the untrusted email string from the request.
// Returns the normalized email, or a 400 CustomError when it is empty or
// malformed.
func NormalizeEmail(raw string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if normalized == "" || !emailPattern.MatchString(normalized) {
		return "", exceptions.ErrInputValidation(fmt.Errorf("%s", msgInvalidEmail))
	}
	return normalized, nil
}

// ValidateOrganizationInputs validates every organization entry of an invite
// request before any SuperTokens or FHIR write happens.
// Parameters: inputs is the list of organization entries supplied by the
// caller; an empty list is valid and resolves to the platform organization.
// Returns a 400 CustomError describing the first invalid entry, or nil when
// every entry is well formed.
func ValidateOrganizationInputs(inputs []OrganizationInput) error {
	for index, input := range inputs {
		if message := organizationInputError(input); message != "" {
			return exceptions.ErrInputValidation(fmt.Errorf("%s %s", fmt.Sprintf(msgOrganizationInput, index), message))
		}
	}
	return nil
}

// organizationInputError checks one organization entry.
// Parameters: input is the raw entry from the invite request.
// Returns the failure message, or an empty string when the entry is valid.
func organizationInputError(input OrganizationInput) string {
	rorID := strings.ToLower(strings.TrimSpace(input.RorID))
	if rorID != "" && !rorIDSuffixPattern.MatchString(rorID) {
		return msgInvalidRorID
	}
	hasID := strings.TrimSpace(input.ID) != ""
	hasName := strings.TrimSpace(input.Name) != ""
	if hasID || hasName {
		return ""
	}
	return msgMissingIdentity
}
