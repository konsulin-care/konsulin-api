package researchers

// Identity is the narrow SuperTokens seam used by the researchers use case.
type Identity interface {
	// GetUserByEmail returns the account for the email, or nil when unknown.
	GetUserByEmail(email string) (*Account, error)
	// SignInUp returns the existing or newly created account and whether it
	// was created by this call.
	SignInUp(email string) (account Account, created bool, err error)
	// Roles returns the role names held by the user.
	Roles(userID string) ([]string, error)
	// AddRole grants the role to the user.
	AddRole(userID, role string) error
	// CreateMagicLink returns a magic-link token/URL for the email.
	CreateMagicLink(email string) (string, error)
}

// Account is the minimal SuperTokens user projection used by this use case.
type Account struct {
	// ID is the SuperTokens user id.
	ID string
}
