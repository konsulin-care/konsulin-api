package researchers

import (
	"context"
	"fmt"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// TestAuditInvite pins that the audit entry carries the caller uid, the sha256
// hex digest of the normalized email and the organization ids, and that the
// plain email never appears in the message or any field.
func TestAuditInvite(t *testing.T) {
	const (
		callerUID = "caller-1"
		email     = "alice@example.com"
		outcome   = inviteOutcomeSent
	)
	orgIDs := []string{"org-1", "org-2"}

	core, observed := observer.New(zap.InfoLevel)
	auditInvite(zap.New(core), callerUID, email, orgIDs, outcome)

	entries := observed.All()
	require.Len(t, entries, 1)
	entry := entries[0]
	assert.Equal(t, zap.InfoLevel, entry.Level)

	fields := entry.ContextMap()
	assert.Equal(t, callerUID, fields["caller_uid"])
	assert.Equal(t, hashEmail(email), fields["email_hash"])
	assert.Equal(t, []interface{}{"org-1", "org-2"}, fields["organization_ids"])
	assert.Equal(t, outcome, fields["outcome"])

	assert.NotContains(t, entry.Message, email)
	for _, field := range entry.Context {
		assert.NotContains(t, fmt.Sprint(field), email)
	}
}

// TestInviteSenderFailureIsNonFatal pins that a magic-link delivery failure or
// an unavailable sender is logged without the plain email and reported as
// invited=false with a nil error.
func TestInviteSenderFailureIsNonFatal(t *testing.T) {
	const (
		callerUID = "caller-1"
		email     = "alice@example.com"
		uid       = "uid-researcher"
		orgID     = "org-1"
	)

	tests := []struct {
		name    string
		sendErr error
	}{
		{name: "sender failure", sendErr: assert.AnError},
		{name: "sender unavailable", sendErr: contracts.ErrMagicLinkUnavailable},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			org := organizationFixture(orgID, "Alpha Clinic")
			core, observed := observer.New(zap.InfoLevel)
			identity := &fakeIdentity{
				signInUpAccount: Account{ID: uid},
				signInUpCreated: true,
				rolesByUser:     map[string][]string{uid: nil},
				magicLink:       "https://auth.example.com/magic#linkCode=abc",
			}
			sender := &fakeMagicLinkSender{err: test.sendErr}
			usecase := NewUsecase(Deps{
				Identity:      identity,
				Organizations: &fakeOrganizationFhirClient{byID: map[string]*fhir_dto.Organization{orgID: &org}},
				Affiliations: &fakeAffiliationInitializer{output: &contracts.ResearcherAffiliationOutput{
					PractitionerID: "prac-1",
					Name:           "Dr. Alice",
					Affiliations:   []contracts.ResearcherAffiliation{{PractitionerRoleID: "role-1", OrganizationID: orgID}},
				}},
				Sender: sender,
				Log:    zap.New(core),
			})

			result, err := usecase.Invite(context.Background(), InviteInput{
				CallerUID:     callerUID,
				Email:         email,
				Name:          "Dr. Alice",
				Organizations: []OrganizationInput{{ID: orgID}},
			})

			require.NoError(t, err)
			require.NotNil(t, result)
			assert.False(t, result.Invited)
			require.Len(t, sender.calls, 1)
			assert.Equal(t, email, sender.calls[0].Email)

			for _, entry := range observed.All() {
				assert.NotContains(t, entry.Message, email)
				for _, field := range entry.Context {
					assert.NotContains(t, fmt.Sprint(field), email)
				}
			}
		})
	}
}
