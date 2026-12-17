package researchers

import (
	"context"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolvePractitioner(t *testing.T) {
	const (
		email    = "researcher@example.com"
		userID   = "uid-123"
		uidPrac  = "prac-by-uid"
		mailPrac = "prac-by-email"
	)

	tests := []struct {
		name               string
		account            *Account
		byIdentifier       map[string][]fhir_dto.Practitioner
		byEmail            map[string][]fhir_dto.Practitioner
		wantAccountID      string
		wantPractitionerID string
		wantEmailCalls     []string
	}{
		{
			name:    "finds the Practitioner by the account's uid identifier before trying email",
			account: &Account{ID: userID},
			byIdentifier: map[string][]fhir_dto.Practitioner{
				constvars.FhirSupertokenSystemIdentifier + "|" + userID: {{ID: uidPrac}},
			},
			byEmail: map[string][]fhir_dto.Practitioner{
				email: {{ID: mailPrac}},
			},
			wantAccountID:      userID,
			wantPractitionerID: uidPrac,
			wantEmailCalls:     nil,
		},
		{
			name:    "falls back to the email search when the uid identifier finds nothing",
			account: &Account{ID: userID},
			byEmail: map[string][]fhir_dto.Practitioner{
				email: {{ID: mailPrac}},
			},
			wantAccountID:      userID,
			wantPractitionerID: mailPrac,
			wantEmailCalls:     []string{email},
		},
		{
			name: "searches by email only and returns no account when the SuperTokens user does not exist",
			byEmail: map[string][]fhir_dto.Practitioner{
				email: {{ID: mailPrac}},
			},
			wantAccountID:      "",
			wantPractitionerID: mailPrac,
			wantEmailCalls:     []string{email},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			identity := &fakeIdentity{accounts: map[string]*Account{}}
			if tt.account != nil {
				identity.accounts[email] = tt.account
			}
			practitioners := &fakePractitionerFhirClient{
				byIdentifier: tt.byIdentifier,
				byEmail:      tt.byEmail,
			}
			uc := NewUsecase(Deps{Identity: identity, Practitioners: practitioners})

			account, practitioner, err := uc.resolvePractitioner(context.Background(), email)

			require.NoError(t, err)
			if tt.wantAccountID == "" {
				assert.Nil(t, account)
			} else {
				require.NotNil(t, account)
				assert.Equal(t, tt.wantAccountID, account.ID)
			}
			require.NotNil(t, practitioner)
			assert.Equal(t, tt.wantPractitionerID, practitioner.ID)
			assert.Equal(t, tt.wantEmailCalls, practitioners.emailCalls)
			if tt.account != nil {
				assert.Equal(t, []identifierLookup{{
					System: constvars.FhirSupertokenSystemIdentifier,
					Value:  tt.account.ID,
				}}, practitioners.identifierCalls)
			} else {
				assert.Empty(t, practitioners.identifierCalls)
			}
		})
	}
}
