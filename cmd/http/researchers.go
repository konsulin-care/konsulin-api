package main

import (
	"github.com/konsulin-care/konsulin-api/internal/app/config"
	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/researchers"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/users"
	"github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/organizations"
	practitionerRoles "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/practitioner_role"
	"github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/practitioners"
)

// newResearcherDirectory builds the researcher lookup/invite use case over
// the process-wide FHIR clients and the same delivery, gateway and identity
// seams the user initializer uses. The FHIR constructors are singletons, so
// the directory shares those clients with the auth use case.
// Parameters: bootstrap carries the internal config and logger; sender
// delivers magic-link invites; gatewayWebhooks and identityClient are the
// optional gateway adapters (nil keeps the matching behavior skipped).
// Returns the constructed use case; nil bootstrap yields a use case with no
// collaborators that fails closed at request time. Never panics.
func newResearcherDirectory(
	bootstrap *config.Bootstrap,
	sender contracts.MagicLinkSender,
	gatewayWebhooks users.GatewayWebhookClient,
	identityClient users.IdentityClient,
) *researchers.Usecase {
	if bootstrap == nil || bootstrap.InternalConfig == nil {
		return researchers.NewUsecase(researchers.Deps{Sender: sender})
	}

	cfg := bootstrap.InternalConfig
	practitionerClient := practitioners.NewPractitionerFhirClient(cfg.FHIR.BaseUrl, bootstrap.Logger)
	practitionerRoleClient := practitionerRoles.NewPractitionerRoleFhirClient(cfg.FHIR.BaseUrl, bootstrap.Logger)
	organizationClient := organizations.NewOrganizationFhirClient(cfg.FHIR.BaseUrl, bootstrap.Logger)

	affiliations := users.NewResearcherAffiliations(users.UserFHIRInitializerDeps{
		PractitionerFhirClient:     practitionerClient,
		PractitionerRoleFhirClient: practitionerRoleClient,
		OrganizationFhirClient:     organizationClient,
		InternalConfig:             cfg,
		Logger:                     bootstrap.Logger,
		GatewayWebhooks:            gatewayWebhooks,
		GatewayAutomationPartyID:   cfg.Gateway.AutomationPartyID,
		IdentityClient:             identityClient,
	})

	return researchers.NewUsecase(researchers.Deps{
		Identity:      researchers.NewSupertokensIdentity(cfg.Supertoken.KonsulinTenantID),
		Practitioners: practitionerClient,
		Roles:         practitionerRoleClient,
		Organizations: organizationClient,
		Affiliations:  affiliations,
		Sender:        sender,
		Log:           bootstrap.Logger,
	})
}
