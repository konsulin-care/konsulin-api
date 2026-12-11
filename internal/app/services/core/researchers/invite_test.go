package researchers

import (
	"context"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// organizationFixture builds an existing organization with an id and a name.
func organizationFixture(id, name string) fhir_dto.Organization {
	return fhir_dto.Organization{ID: id, ResourceType: constvars.ResourceOrganization, Name: name}
}

// TestInvite covers the three invite outcomes: a brand-new researcher that is
// created and invited, an existing researcher re-invited for the same
// organization (no-op, no email) and an existing researcher gaining an extra
// affiliation (no email).
func TestInvite(t *testing.T) {
	const (
		rawEmail   = "  Alice@Example.COM  "
		email      = "alice@example.com"
		callerUID  = "caller-1"
		uid        = "uid-researcher"
		pracID     = "prac-1"
		pracName   = "Dr. Alice"
		roleOneID  = "role-1"
		roleTwoID  = "role-2"
		orgOneID   = "org-1"
		orgOneName = "Alpha Clinic"
		orgTwoID   = "org-2"
		orgTwoName = "Beta Clinic"
		magicLink  = "https://auth.example.com/magic#linkCode=abc"
	)

	orgOne := organizationFixture(orgOneID, orgOneName)
	orgTwo := organizationFixture(orgTwoID, orgTwoName)
	organizations := map[string]*fhir_dto.Organization{
		orgOneID: &orgOne,
		orgTwoID: &orgTwo,
	}

	tests := []struct {
		name              string
		organizations     []OrganizationInput
		signInUpCreated   bool
		roles             []string
		output            *contracts.ResearcherAffiliationOutput
		wantCreated       bool
		wantInvited       bool
		wantAffiliations  []Affiliation
		wantAddRoleCalls  []addRoleCall
		wantMagicLinkCall []string
		wantSenderEmails  []string
	}{
		{
			name:            "new researcher is created and invited",
			organizations:   []OrganizationInput{{ID: orgOneID}},
			signInUpCreated: true,
			roles:           nil,
			output: &contracts.ResearcherAffiliationOutput{
				PractitionerID: pracID,
				Name:           pracName,
				Affiliations:   []contracts.ResearcherAffiliation{{PractitionerRoleID: roleOneID, OrganizationID: orgOneID}},
			},
			wantCreated: true,
			wantInvited: true,
			wantAffiliations: []Affiliation{{
				PractitionerRoleID: roleOneID,
				OrganizationID:     orgOneID,
				OrganizationName:   orgOneName,
			}},
			wantAddRoleCalls:  []addRoleCall{{UserID: uid, Role: constvars.KonsulinRoleResearcher}},
			wantMagicLinkCall: []string{email},
			wantSenderEmails:  []string{email},
		},
		{
			name:            "existing researcher re-invited for the same organization gets no email",
			organizations:   []OrganizationInput{{ID: orgOneID}},
			signInUpCreated: false,
			roles:           []string{constvars.KonsulinRolePatient, constvars.KonsulinRoleResearcher},
			output: &contracts.ResearcherAffiliationOutput{
				PractitionerID: pracID,
				Name:           "Dr. Alice Existing",
				Affiliations:   []contracts.ResearcherAffiliation{{PractitionerRoleID: roleOneID, OrganizationID: orgOneID}},
			},
			wantCreated: false,
			wantInvited: false,
			wantAffiliations: []Affiliation{{
				PractitionerRoleID: roleOneID,
				OrganizationID:     orgOneID,
				OrganizationName:   orgOneName,
			}},
			wantAddRoleCalls:  nil,
			wantMagicLinkCall: nil,
			wantSenderEmails:  nil,
		},
		{
			name:            "existing researcher invited to an extra organization gets the affiliation without an email",
			organizations:   []OrganizationInput{{ID: orgOneID}, {ID: orgTwoID}},
			signInUpCreated: false,
			roles:           []string{constvars.KonsulinRoleResearcher},
			output: &contracts.ResearcherAffiliationOutput{
				PractitionerID: pracID,
				Name:           "Dr. Alice Existing",
				Affiliations: []contracts.ResearcherAffiliation{
					{PractitionerRoleID: roleOneID, OrganizationID: orgOneID},
					{PractitionerRoleID: roleTwoID, OrganizationID: orgTwoID},
				},
			},
			wantCreated: false,
			wantInvited: false,
			wantAffiliations: []Affiliation{
				{PractitionerRoleID: roleOneID, OrganizationID: orgOneID, OrganizationName: orgOneName},
				{PractitionerRoleID: roleTwoID, OrganizationID: orgTwoID, OrganizationName: orgTwoName},
			},
			wantAddRoleCalls:  nil,
			wantMagicLinkCall: nil,
			wantSenderEmails:  nil,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			identity := &fakeIdentity{
				signInUpAccount: Account{ID: uid},
				signInUpCreated: test.signInUpCreated,
				rolesByUser:     map[string][]string{uid: test.roles},
				magicLink:       magicLink,
			}
			organizations := &fakeOrganizationFhirClient{byID: organizations}
			affiliations := &fakeAffiliationInitializer{output: test.output}
			sender := &fakeMagicLinkSender{}
			usecase := NewUsecase(Deps{
				Identity:      identity,
				Organizations: organizations,
				Affiliations:  affiliations,
				Sender:        sender,
			})

			result, err := usecase.Invite(context.Background(), InviteInput{
				CallerUID:     callerUID,
				Email:         rawEmail,
				Name:          "Dr. Alice",
				Organizations: test.organizations,
			})

			require.NoError(t, err)
			require.NotNil(t, result)
			assert.Equal(t, pracID, result.PractitionerID)
			assert.Equal(t, test.output.Name, result.Name)
			assert.Equal(t, test.wantCreated, result.Created)
			assert.Equal(t, test.wantInvited, result.Invited)
			assert.Equal(t, test.wantAffiliations, result.Affiliations)
			assert.Equal(t, []string{email}, identity.signInUpCalls)
			assert.Equal(t, test.wantAddRoleCalls, identity.addRoleCalls)
			assert.Equal(t, test.wantMagicLinkCall, identity.magicLinkCalls)

			wantOrgIDs := make([]string, 0, len(test.organizations))
			for _, input := range test.organizations {
				wantOrgIDs = append(wantOrgIDs, input.ID)
			}
			require.Len(t, affiliations.calls, 1)
			assert.Equal(t, contracts.ResearcherAffiliationInput{
				Email:            email,
				SuperTokenUserID: uid,
				Name:             "Dr. Alice",
				OrganizationIDs:  wantOrgIDs,
			}, affiliations.calls[0])

			var wantSenderURLs []string
			for range test.wantSenderEmails {
				wantSenderURLs = append(wantSenderURLs, "https://auth.example.com/magic?redirectToPath=%2Fresearch#linkCode=abc")
			}
			var sentEmails []string
			var sentURLs []string
			for _, call := range sender.calls {
				sentEmails = append(sentEmails, call.Email)
				sentURLs = append(sentURLs, call.URL)
			}
			assert.Equal(t, test.wantSenderEmails, sentEmails)
			assert.Equal(t, wantSenderURLs, sentURLs)
		})
	}
}

// TestInviteInvalidOrganizationCreatesNothing pins that an unknown organization
// id aborts the invite before any SuperTokens or affiliation write.
func TestInviteInvalidOrganizationCreatesNothing(t *testing.T) {
	const email = "alice@example.com"

	identity := &fakeIdentity{
		signInUpAccount: Account{ID: "uid-researcher"},
		signInUpCreated: true,
	}
	organizations := &fakeOrganizationFhirClient{byID: map[string]*fhir_dto.Organization{}}
	affiliations := &fakeAffiliationInitializer{}
	sender := &fakeMagicLinkSender{}
	usecase := NewUsecase(Deps{
		Identity:      identity,
		Organizations: organizations,
		Affiliations:  affiliations,
		Sender:        sender,
	})

	result, err := usecase.Invite(context.Background(), InviteInput{
		CallerUID:     "caller-1",
		Email:         email,
		Organizations: []OrganizationInput{{ID: "org-unknown"}},
	})

	require.Error(t, err)
	assert.Nil(t, result)
	assert.Empty(t, identity.signInUpCalls)
	assert.Empty(t, affiliations.calls)
	assert.Empty(t, sender.calls)
}
