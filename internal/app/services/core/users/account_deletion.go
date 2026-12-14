package users

import (
	"context"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"

	"github.com/supertokens/supertokens-golang/supertokens"
	"go.uber.org/zap"
)

// accountDeletionService deletes SuperTokens accounts after a successful FHIR
// purge. supertokens.DeleteUser also revokes all of the user's sessions.
type accountDeletionService struct {
	log      *zap.Logger
	deleteFn func(userID string) error
}

// NewUserAccountDeleter returns an UserAccountDeleter backed by the
// SuperTokens Go SDK. deleteFn is injectable for tests.
//
// The wiring deliberately passes supertokens.DeleteUser unwrapped: unlike the
// passwordless, userroles and session recipe helpers, DeleteUser(userId string)
// exposes no userContext parameter, so the SDK builds an empty user context
// internally and still writes its process-global querier cache tag
// unsynchronised. utils.CoreCallContext cannot reach this call, and it is left
// as-is rather than wrapped in a package mutex that would not cover the other
// writers. It fires once per account purge.
func NewUserAccountDeleter(logger *zap.Logger) contracts.UserAccountDeleter {
	return &accountDeletionService{
		log:      logger,
		deleteFn: supertokens.DeleteUser,
	}
}

// DeleteUserAccount permanently deletes the SuperTokens account for userID,
// which also revokes all active sessions for that user.
func (s *accountDeletionService) DeleteUserAccount(_ context.Context, userID string) error {
	s.log.Info("accountDeletionService.DeleteUserAccount called",
		zap.String(constvars.LoggingUserIDKey, userID))
	if err := s.deleteFn(userID); err != nil {
		s.log.Error("accountDeletionService.DeleteUserAccount failed",
			zap.String(constvars.LoggingUserIDKey, userID),
			zap.Error(err))
		return err
	}
	return nil
}
