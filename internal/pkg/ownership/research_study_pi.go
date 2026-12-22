package ownership

import (
	"errors"
	"fmt"
	"strings"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"

	"github.com/tidwall/gjson"
)

// ErrStudyWriteForbidden reports that the caller may not create or edit the
// ResearchStudy: only its principal investigator may, and the principal
// investigator cannot be transferred.
var ErrStudyWriteForbidden = errors.New("research study write requires the principal investigator")

// StudyPrincipalInvestigator returns the normalized principalInvestigator
// reference of a ResearchStudy body.
//
// Parameters: raw is the ResearchStudy JSON body.
// Returns: the "Type/id" reference, or "" when the study names none.
func StudyPrincipalInvestigator(raw []byte) string {
	if !gjson.ValidBytes(raw) {
		return ""
	}
	return normalizeReference(gjson.GetBytes(raw, "principalInvestigator.reference").String())
}

// ValidateStudyCreate checks a ResearchStudy create body: the principal
// investigator must be one of the caller's active researcher PractitionerRoles.
// Superadmin bypasses the check.
//
// Parameters: body is the ResearchStudy JSON body; oc is the caller's ownership
// context (ResearcherRoles must already be resolved).
// Returns: ErrStudyWriteForbidden (wrapped) when the rule fails, nil otherwise.
func ValidateStudyCreate(body []byte, oc *OwnershipContext) error {
	if oc.HasSuperadminRole {
		return nil
	}
	pi := StudyPrincipalInvestigator(body)
	if pi == "" {
		return fmt.Errorf("%w: a new study must name a principalInvestigator", ErrStudyWriteForbidden)
	}
	roleID, ok := strings.CutPrefix(pi, constvars.ResourcePractitionerRole+"/")
	if !ok {
		return fmt.Errorf("%w: principalInvestigator %q must reference a PractitionerRole", ErrStudyWriteForbidden, pi)
	}
	if !oc.HoldsResearcherRole(roleID) {
		return fmt.Errorf("%w: PractitionerRole %q is not one of the caller's researcher roles", ErrStudyWriteForbidden, roleID)
	}
	return nil
}

// ValidateStudyUpdate checks a ResearchStudy update body against the stored
// study: the stored principal investigator must belong to the caller (one of
// their researcher PractitionerRoles, or their own Practitioner for legacy
// studies) and the body must keep it unchanged. Superadmin bypasses the check.
//
// Parameters: stored is the stored ResearchStudy JSON; body is the replacement
// body; oc is the caller's ownership context, carrying the caller's Practitioner
// id and resolved researcher roles.
// Returns: ErrStudyWriteForbidden (wrapped) when the rule fails, nil otherwise.
func ValidateStudyUpdate(stored, body []byte, oc *OwnershipContext) error {
	if oc.HasSuperadminRole {
		return nil
	}
	storedPI := StudyPrincipalInvestigator(stored)
	if storedPI == "" {
		return fmt.Errorf("%w: the stored study names no principalInvestigator", ErrStudyWriteForbidden)
	}
	if !principalInvestigatorOwned(storedPI, oc) {
		return fmt.Errorf("%w: principalInvestigator %q belongs to another practitioner", ErrStudyWriteForbidden, storedPI)
	}
	if pi := StudyPrincipalInvestigator(body); pi != storedPI {
		return fmt.Errorf("%w: principalInvestigator cannot change from %q to %q", ErrStudyWriteForbidden, storedPI, pi)
	}
	return nil
}

// principalInvestigatorOwned reports whether the stored principal investigator
// reference belongs to the caller: a researcher PractitionerRole the caller
// holds, or (legacy studies) the caller's own Practitioner.
//
// Parameters: pi is the normalized principalInvestigator reference; oc is the
// caller's ownership context.
// Returns: true when the caller is the principal investigator.
func principalInvestigatorOwned(pi string, oc *OwnershipContext) bool {
	if roleID, ok := strings.CutPrefix(pi, constvars.ResourcePractitionerRole+"/"); ok {
		return oc.HoldsResearcherRole(roleID)
	}
	if practitionerID, ok := strings.CutPrefix(pi, constvars.ResourcePractitioner+"/"); ok {
		_, owned := oc.PractitionerIDs[practitionerID]
		return owned
	}
	return false
}
