package researchers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/utils"

	"go.uber.org/zap"
)

// inviteRedirectPath is the frontend route a researcher lands on after using
// the invite magic link.
const inviteRedirectPath = "/research"

// InviteInput is the payload used to register or invite a collaborating
// researcher.
type InviteInput struct {
	// CallerUID is the SuperTokens user id of the caller, used for audit logs.
	CallerUID string
	// Email is the untrusted researcher email; it is normalized by Invite.
	Email string
	// Name is the display name applied only when a Practitioner is created.
	Name string
	// Organizations lists the organizations the researcher collaborates with.
	// An empty list resolves to the platform organization.
	Organizations []OrganizationInput
}

// InviteResult is the raw JSON body returned by the researcher invite
// endpoint.
type InviteResult struct {
	PractitionerID string        `json:"practitionerId"`
	Name           string        `json:"name"`
	Created        bool          `json:"created"`
	Invited        bool          `json:"invited"`
	Affiliations   []Affiliation `json:"affiliations"`
}

// Invite registers or invites a collaborating researcher idempotently.
// It validates and resolves every organization before any SuperTokens or FHIR
// write so a bad entry never leaves a half-created researcher. It only sends
// the magic-link invite when the account was created or gained the Researcher
// role; a delivery failure is logged and reported as invited=false.
// Parameters: ctx bounds the calls, input carries the caller, email, name and
// organization entries.
// Returns the invite result, or an error when validation, resolution or a
// required write fails.
func (uc *Usecase) Invite(ctx context.Context, input InviteInput) (*InviteResult, error) {
	email, err := NormalizeEmail(input.Email)
	if err != nil {
		return nil, err
	}
	if err := ValidateOrganizationInputs(input.Organizations); err != nil {
		return nil, err
	}

	organizations, err := uc.resolveOrganizations(ctx, input.Organizations)
	if err != nil {
		return nil, err
	}

	uid, createdAccount, roleGranted, err := uc.ensureResearcherAccount(email)
	if err != nil {
		return nil, err
	}

	output, err := uc.Affiliations.EnsureResearcherAffiliations(ctx, contracts.ResearcherAffiliationInput{
		Email:            email,
		SuperTokenUserID: uid,
		Name:             input.Name,
		OrganizationIDs:  organizationIDs(organizations),
	})
	if err != nil {
		return nil, err
	}

	invited := false
	if createdAccount || roleGranted {
		invited = uc.sendInvite(ctx, email)
	}

	uc.logInvite(input.CallerUID, email, organizations)

	return &InviteResult{
		PractitionerID: output.PractitionerID,
		Name:           output.Name,
		Created:        createdAccount,
		Invited:        invited,
		Affiliations:   mapAffiliations(output.Affiliations, organizations),
	}, nil
}

// organizationIDs extracts the ids of the resolved organizations in order.
// Parameters: organizations are the resolved organizations.
// Returns the organization id slice handed to the affiliation initializer.
func organizationIDs(organizations []ResolvedOrganization) []string {
	ids := make([]string, 0, len(organizations))
	for _, organization := range organizations {
		ids = append(ids, organization.ID)
	}
	return ids
}

// mapAffiliations joins the affiliation roles with the resolved organization
// names so the response never needs another FHIR lookup.
// Parameters: affiliations are the ensured roles, organizations are the
// resolved organizations of the request.
// Returns the response affiliations with their organization names.
func mapAffiliations(affiliations []contracts.ResearcherAffiliation, organizations []ResolvedOrganization) []Affiliation {
	names := make(map[string]string, len(organizations))
	for _, organization := range organizations {
		names[organization.ID] = organization.Name
	}

	result := make([]Affiliation, 0, len(affiliations))
	for _, affiliation := range affiliations {
		result = append(result, Affiliation{
			PractitionerRoleID: affiliation.PractitionerRoleID,
			OrganizationID:     affiliation.OrganizationID,
			OrganizationName:   names[affiliation.OrganizationID],
		})
	}
	return result
}

// sendInvite creates the magic link and delivers it to the researcher.
// A failed generation or delivery is logged and never fails the invite.
// Parameters: ctx bounds the delivery call, email is the normalized address.
// Returns true when the magic link was generated and sent.
func (uc *Usecase) sendInvite(ctx context.Context, email string) bool {
	link, err := uc.Identity.CreateMagicLink(email)
	if err != nil {
		uc.Log.Warn("failed to create researcher magic link",
			zap.String("emailHash", hashEmail(email)),
			zap.Error(err),
		)
		return false
	}

	link = utils.AppendRedirectToMagicLink(link, inviteRedirectPath)
	if err := uc.Sender.SendMagicLink(ctx, contracts.SendMagicLinkInput{URL: link, Email: email}); err != nil {
		uc.Log.Warn("failed to send researcher magic link",
			zap.String("emailHash", hashEmail(email)),
			zap.Error(err),
		)
		return false
	}
	return true
}

// logInvite writes the invite audit entry. The email is only ever logged as a
// sha256 hex digest.
// Parameters: callerUID is the caller's SuperTokens user id, email is the
// normalized researcher email, organizations are the resolved organizations.
func (uc *Usecase) logInvite(callerUID, email string, organizations []ResolvedOrganization) {
	uc.Log.Info("researcher invited",
		zap.String("callerUid", callerUID),
		zap.String("emailHash", hashEmail(email)),
		zap.Strings("organizationIds", organizationIDs(organizations)),
	)
}

// hashEmail returns the sha256 hex digest of the normalized email.
// Parameters: email is the normalized address.
// Returns the hex-encoded digest used in audit log lines.
func hashEmail(email string) string {
	sum := sha256.Sum256([]byte(email))
	return hex.EncodeToString(sum[:])
}
