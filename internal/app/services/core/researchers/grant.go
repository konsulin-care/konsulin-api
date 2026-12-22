package researchers

import (
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
)

// ensureResearcherAccount signs the email in or up and guarantees the account
// holds the Researcher role without disturbing any of its other roles.
// It never removes or replaces roles and only ever calls AddRole with the
// Researcher role.
// Parameters: email is the already normalized email address.
// Returns the SuperTokens user id, whether the account was newly created,
// whether the Researcher role was granted by this call, and any identity error.
func (uc *Usecase) ensureResearcherAccount(email string) (uid string, createdAccount, roleGranted bool, err error) {
	account, created, err := uc.Identity.SignInUp(email)
	if err != nil {
		return "", false, false, err
	}
	uid = account.ID

	roles, err := uc.Identity.Roles(uid)
	if err != nil {
		return uid, created, false, err
	}
	if containsResearcherRole(roles) {
		return uid, created, false, nil
	}

	if err := uc.Identity.AddRole(uid, constvars.KonsulinRoleResearcher); err != nil {
		return uid, created, false, err
	}
	return uid, created, true, nil
}

// containsResearcherRole reports whether the Researcher role is already held.
// Parameters: roles are the role names returned for the user.
// Returns true when the Researcher role is present.
func containsResearcherRole(roles []string) bool {
	for _, role := range roles {
		if role == constvars.KonsulinRoleResearcher {
			return true
		}
	}
	return false
}
