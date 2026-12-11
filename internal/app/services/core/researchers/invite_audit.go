package researchers

import (
	"crypto/sha256"
	"encoding/hex"

	"go.uber.org/zap"
)

// Invite audit outcome values recorded alongside the caller, email hash and
// organization ids.
const (
	// inviteOutcomeSent means the magic-link invite was generated and sent.
	inviteOutcomeSent = "invited"
	// inviteOutcomeSkipped means no email was sent (existing researcher or a
	// failed delivery).
	inviteOutcomeSkipped = "not_invited"
)

// auditInvite writes the invite audit entry. The normalized email is only ever
// logged as a sha256 hex digest, never in plain text.
// Parameters: log is the structured logger (a nil logger falls back to a no-op
// logger), callerUID is the caller's SuperTokens user id, normalizedEmail is
// the trimmed lowercased researcher email, orgIDs are the resolved organization
// ids and outcome records whether an invite email was sent.
func auditInvite(log *zap.Logger, callerUID, normalizedEmail string, orgIDs []string, outcome string) {
	if log == nil {
		log = zap.NewNop()
	}
	log.Info("researcher invite audit",
		zap.String("caller_uid", callerUID),
		zap.String("email_hash", hashEmail(normalizedEmail)),
		zap.Strings("organization_ids", orgIDs),
		zap.String("outcome", outcome),
	)
}

// hashEmail returns the sha256 hex digest of the normalized email.
// Parameters: email is the normalized address.
// Returns the hex-encoded digest used in audit log lines.
func hashEmail(email string) string {
	sum := sha256.Sum256([]byte(email))
	return hex.EncodeToString(sum[:])
}
