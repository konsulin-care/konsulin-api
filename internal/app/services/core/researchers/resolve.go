package researchers

import (
	"context"
	"strings"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
)

// resolvePractitioner resolves the SuperTokens account and the FHIR
// Practitioner for an email, using the same order as the users lookup: the
// supertoken uid identifier first, then the email search parameter.
// Parameters: ctx bounds the calls, email is the normalized researcher email.
// Returns the account (nil when unknown), the Practitioner (nil when absent)
// and an error when a lookup fails.
func (uc *Usecase) resolvePractitioner(ctx context.Context, email string) (*Account, *fhir_dto.Practitioner, error) {
	account, err := uc.Identity.GetUserByEmail(email)
	if err != nil {
		return nil, nil, err
	}
	practitioner, err := uc.findPractitioner(ctx, account, email)
	if err != nil {
		return nil, nil, err
	}
	return account, practitioner, nil
}

// findPractitioner searches the Practitioner by the account's supertoken uid
// identifier first (the stable per-user key) and falls back to the email
// search parameter for legacy resources created before the identifier scheme.
// Parameters: ctx bounds the calls, account may be nil, email is the fallback.
// Returns the first match or nil when nothing matches.
func (uc *Usecase) findPractitioner(ctx context.Context, account *Account, email string) (*fhir_dto.Practitioner, error) {
	if account != nil && strings.TrimSpace(account.ID) != "" {
		practitioners, err := uc.Practitioners.FindPractitionerByIdentifier(
			ctx,
			constvars.FhirSupertokenSystemIdentifier,
			account.ID,
		)
		if err != nil {
			return nil, err
		}
		if len(practitioners) > 0 {
			return &practitioners[0], nil
		}
	}
	if strings.TrimSpace(email) == "" {
		return nil, nil
	}
	practitioners, err := uc.Practitioners.FindPractitionerByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if len(practitioners) > 0 {
		return &practitioners[0], nil
	}
	return nil, nil
}
