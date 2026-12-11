package researchers

import (
	"errors"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEnsureResearcherAccount covers the three Researcher role outcomes:
// a fresh account, an existing account without the role and an existing
// researcher. It pins that no role other than Researcher is ever added and
// that existing roles are preserved.
func TestEnsureResearcherAccount(t *testing.T) {
	const (
		email = "researcher@example.com"
		uid   = "uid-researcher"
	)

	existingRoles := []string{constvars.KonsulinRolePatient, constvars.KonsulinRoleClinicAdmin}

	tests := []struct {
		name            string
		signInUpCreated bool
		roles           []string
		signInUpErr     error
		rolesErr        error
		addRoleErr      error
		wantCreated     bool
		wantGranted     bool
		wantAddCalls    []addRoleCall
		wantErr         bool
	}{
		{
			name:            "new account is created and granted the role",
			signInUpCreated: true,
			roles:           nil,
			wantCreated:     true,
			wantGranted:     true,
			wantAddCalls: []addRoleCall{
				{UserID: uid, Role: constvars.KonsulinRoleResearcher},
			},
		},
		{
			name:            "existing account without the role gains it and keeps its roles",
			signInUpCreated: false,
			roles:           existingRoles,
			wantCreated:     false,
			wantGranted:     true,
			wantAddCalls: []addRoleCall{
				{UserID: uid, Role: constvars.KonsulinRoleResearcher},
			},
		},
		{
			name:            "existing researcher needs no add-role call",
			signInUpCreated: false,
			roles:           append(existingRoles, constvars.KonsulinRoleResearcher),
			wantCreated:     false,
			wantGranted:     false,
			wantAddCalls:    nil,
		},
		{
			name:        "sign in up error is propagated",
			signInUpErr: errors.New("sign in up failed"),
			wantErr:     true,
		},
		{
			name:     "roles error is propagated",
			rolesErr: errors.New("roles failed"),
			wantErr:  true,
		},
		{
			name:       "add role error is propagated",
			roles:      nil,
			addRoleErr: errors.New("add role failed"),
			wantErr:    true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			identity := &fakeIdentity{
				signInUpAccount: Account{ID: uid},
				signInUpCreated: test.signInUpCreated,
				signInUpErr:     test.signInUpErr,
				rolesByUser:     map[string][]string{uid: test.roles},
				rolesErr:        test.rolesErr,
				addRoleErr:      test.addRoleErr,
			}
			usecase := NewUsecase(Deps{Identity: identity})

			gotUID, gotCreated, gotGranted, err := usecase.ensureResearcherAccount(email)

			if test.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, uid, gotUID)
			assert.Equal(t, test.wantCreated, gotCreated)
			assert.Equal(t, test.wantGranted, gotGranted)
			assert.Equal(t, []string{email}, identity.signInUpCalls)
			assert.Equal(t, test.wantAddCalls, identity.addRoleCalls)
		})
	}
}
