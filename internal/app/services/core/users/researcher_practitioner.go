package users

import (
	"context"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
)

// ensureResearcherPractitioner resolves the researcher's Practitioner by the
// supertoken uid identifier first, then by email. An existing Practitioner is
// reused as-is (its stored name is never touched) and its missing uid
// identifier is stamped; otherwise a new Practitioner is created with the
// given name. After a create, the new identity is registered with the gateway
// identity plane on a best-effort basis.
// Parameters: ctx bounds the FHIR and gateway calls, email identifies the
// researcher, uid is the SuperTokens user id, name is the optional display name
// used only when a Practitioner is created.
// Returns the Practitioner, whether it was created, and any hard error.
func (uc *userUsecase) ensureResearcherPractitioner(ctx context.Context, email, uid, name string) (*fhir_dto.Practitioner, bool, error) {
	practitioners, err := uc.lookupPractitioner(ctx, email, "", uid)
	if err != nil {
		return nil, false, err
	}
	if len(practitioners) > 0 {
		practitioner, ensureErr := uc.ensurePractitionerIdentifiers(ctx, &practitioners[0], email, "", uid)
		if ensureErr != nil {
			return nil, false, ensureErr
		}
		return practitioner, false, nil
	}

	practitioner, err := uc.createNewPractitionerNamed(ctx, email, "", uid, name)
	if err != nil {
		return nil, false, err
	}

	// Best-effort: skipped without a (enabled) identity client and failures
	// are logged only, never surfaced to the caller.
	uc.registerNewUserIdentities(ctx, &contracts.InitializeNewUserFHIRResourcesInput{
		Email:            email,
		SuperTokenUserID: uid,
	}, &contracts.InitializeNewUserFHIRResourcesOutput{
		PractitionerID: practitioner.ID,
	})

	return practitioner, true, nil
}
