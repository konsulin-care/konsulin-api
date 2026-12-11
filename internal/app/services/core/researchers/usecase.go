package researchers

import (
	"github.com/konsulin-care/konsulin-api/internal/app/contracts"

	"go.uber.org/zap"
)

// Lookup status values returned by the researcher lookup endpoint.
const (
	// StatusResearcher means the email belongs to a user holding at least one
	// active researcher PractitionerRole.
	StatusResearcher = "researcher"
	// StatusNotResearcher means the account or Practitioner exists but no
	// active researcher role was found.
	StatusNotResearcher = "not_researcher"
	// StatusNotFound means neither a SuperTokens account nor a Practitioner
	// exists for the email.
	StatusNotFound = "not_found"
)

// logPrefix namespaces every log entry emitted by this use case.
const logPrefix = "researchersUsecase."

// LookupResult is the raw JSON body returned by the researcher lookup
// endpoint. It never exposes email, telecom or SuperTokens identifiers.
type LookupResult struct {
	Status         string        `json:"status"`
	PractitionerID string        `json:"practitionerId,omitempty"`
	Name           string        `json:"name,omitempty"`
	Affiliations   []Affiliation `json:"affiliations"`
}

// Affiliation is one active researcher PractitionerRole and the organization
// it links the researcher to.
type Affiliation struct {
	PractitionerRoleID string `json:"practitionerRoleId"`
	OrganizationID     string `json:"organizationId"`
	OrganizationName   string `json:"organizationName"`
}

// Deps bundles the narrow seams the researchers use case depends on.
type Deps struct {
	// Identity is the SuperTokens identity seam (lookup, sign-in/up, roles).
	Identity Identity
	// Practitioners resolves and creates Practitioner FHIR resources.
	Practitioners contracts.PractitionerFhirClient
	// Roles resolves and creates PractitionerRole FHIR resources.
	Roles contracts.PractitionerRoleFhirClient
	// Organizations resolves and creates Organization FHIR resources.
	Organizations contracts.OrganizationFhirClient
	// Affiliations ensures the researcher Practitioner and its roles exist.
	Affiliations contracts.ResearcherAffiliationInitializer
	// Sender delivers the magic-link invite to the researcher.
	Sender contracts.MagicLinkSender
	// Log is the structured logger; nil falls back to a no-op logger.
	Log *zap.Logger
}

// Usecase implements the researcher lookup and invite behaviors.
type Usecase struct {
	Deps
}

// NewUsecase builds a Usecase from its dependencies.
// Parameters: deps holds the identity, FHIR and delivery seams.
// Returns the constructed use case; a nil logger is replaced by a no-op logger.
func NewUsecase(deps Deps) *Usecase {
	if deps.Log == nil {
		deps.Log = zap.NewNop()
	}
	return &Usecase{Deps: deps}
}
