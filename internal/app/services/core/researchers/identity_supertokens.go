package researchers

import (
	"errors"
	"fmt"

	"github.com/konsulin-care/konsulin-api/internal/pkg/utils"

	"github.com/supertokens/supertokens-golang/recipe/passwordless"
	"github.com/supertokens/supertokens-golang/recipe/userroles"
)

// errNilRolesResponse reports a SuperTokens roles call that returned no OK body.
var errNilRolesResponse = errors.New("unexpected nil response when getting roles for user")

// supertokensIdentity adapts the SuperTokens SDK recipes to the Identity seam.
type supertokensIdentity struct {
	tenantID string
}

// NewSupertokensIdentity builds the SuperTokens-backed Identity adapter.
// Parameters: tenantID is the SuperTokens tenant all SDK calls run against.
// Returns an Identity that maps each method to exactly one SDK recipe call.
func NewSupertokensIdentity(tenantID string) Identity {
	return &supertokensIdentity{tenantID: tenantID}
}

// GetUserByEmail returns the account for the email, or nil when unknown.
func (i *supertokensIdentity) GetUserByEmail(email string) (*Account, error) {
	user, err := passwordless.GetUserByEmail(i.tenantID, email, utils.CoreCallContext())
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, nil
	}
	return &Account{ID: user.ID}, nil
}

// SignInUp returns the existing or newly created account and whether it was
// created by this call.
func (i *supertokensIdentity) SignInUp(email string) (Account, bool, error) {
	response, err := passwordless.SignInUpByEmail(i.tenantID, email, utils.CoreCallContext())
	if err != nil {
		return Account{}, false, err
	}
	return Account{ID: response.User.ID}, response.CreatedNewUser, nil
}

// Roles returns the role names held by the user.
func (i *supertokensIdentity) Roles(userID string) ([]string, error) {
	response, err := userroles.GetRolesForUser(i.tenantID, userID, utils.CoreCallContext())
	if err != nil {
		return nil, err
	}
	if response.OK == nil {
		return nil, errNilRolesResponse
	}
	return response.OK.Roles, nil
}

// AddRole grants the role to the user, turning an unknown role into an error.
func (i *supertokensIdentity) AddRole(userID, role string) error {
	response, err := userroles.AddRoleToUser(i.tenantID, userID, role, utils.CoreCallContext())
	if err != nil {
		return err
	}
	if response.UnknownRoleError != nil {
		return fmt.Errorf("unknown role %q for user %q", role, userID)
	}
	if response.OK == nil {
		return fmt.Errorf("unexpected nil response when adding role %q", role)
	}
	return nil
}

// CreateMagicLink returns a magic-link token/URL for the email.
func (i *supertokensIdentity) CreateMagicLink(email string) (string, error) {
	return passwordless.CreateMagicLinkByEmail(i.tenantID, email, utils.CoreCallContext())
}
