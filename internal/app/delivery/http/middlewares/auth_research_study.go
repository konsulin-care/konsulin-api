package middlewares

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/konsulin-care/konsulin-api/internal/pkg/ownership"
	"github.com/konsulin-care/konsulin-api/internal/pkg/utils"

	"github.com/casbin/casbin/v2"
)

// errClientStudyIndexMismatch is the client-facing message for a ResearchStudy
// whose collaborator tags do not match its collaborator extensions.
const errClientStudyIndexMismatch = "the study's collaborator tags do not match its collaborators; resubmit the study with its current meta tags"

// studyWriteDeniedError marks a ResearchStudy write the caller may not perform
// (403). It wraps the ownership engine's ErrStudyWriteForbidden.
type studyWriteDeniedError struct{ err error }

// rbacDeniedError marks a request no session role is authorized to perform
// (403). It keeps a policy/ownership denial distinct from an identity failure.
type rbacDeniedError struct{ err error }

// Error returns the underlying rejection message.
func (e *rbacDeniedError) Error() string { return e.err.Error() }

// Unwrap exposes the wrapped rejection for errors.Is/errors.As.
func (e *rbacDeniedError) Unwrap() error { return e.err }

// Error returns the underlying ownership error message.
func (e *studyWriteDeniedError) Error() string { return e.err.Error() }

// Unwrap exposes the wrapped ownership error for errors.Is/errors.As.
func (e *studyWriteDeniedError) Unwrap() error { return e.err }

// studyIndexMismatchError marks a ResearchStudy whose collaborator tags do not
// match its collaborator extensions (422). It wraps the ownership engine's
// ErrCollaboratorIndexMismatch.
type studyIndexMismatchError struct{ err error }

// Error returns the underlying ownership error message.
func (e *studyIndexMismatchError) Error() string { return e.err.Error() }

// Unwrap exposes the wrapped ownership error for errors.Is/errors.As.
func (e *studyIndexMismatchError) Unwrap() error { return e.err }

// authErrorResponse maps an Auth middleware rejection to the response error the
// handler writes. Study write failures keep distinct statuses (403 for a
// non-principal-investigator write, 422 for an inconsistent collaborator index),
// referral rejections stay 403, everything else keeps the legacy 401.
//
// Parameters: err is the rejection returned by the auth checks.
// Returns: the error to hand to utils.BuildErrorResponse.
func authErrorResponse(err error) error {
	var rbacDenied *rbacDeniedError
	if errors.As(err, &rbacDenied) {
		return exceptions.BuildNewCustomError(err, constvars.StatusForbidden,
			constvars.ErrClientNotAuthorized, "forbidden")
	}
	var mismatch *studyIndexMismatchError
	if errors.As(err, &mismatch) {
		return exceptions.BuildNewCustomError(err, constvars.StatusUnprocessableEntity,
			errClientStudyIndexMismatch, "research study collaborator index mismatch")
	}
	var denied *studyWriteDeniedError
	if errors.As(err, &denied) {
		return exceptions.BuildNewCustomError(err, constvars.StatusForbidden,
			constvars.ErrClientNotAuthorized, "forbidden")
	}
	var rfErr *referralForbiddenError
	if errors.As(err, &rfErr) {
		return exceptions.BuildNewCustomError(err, constvars.StatusForbidden,
			constvars.ErrClientNotAuthorized, "forbidden")
	}
	return exceptions.ErrAuthInvalidRole(err)
}

// checkResearchStudyWrite gates ResearchStudy POST and PUT requests: the
// collaborator tag/extension index must be consistent for every writer, and the
// per-method principal-investigator rules apply on top. Superadmin bypasses the
// rules, and callers whose session roles the policy does not allow for the
// method are left to enforceRBAC so the denial keeps its usual shape.
//
// Parameters: ctx is the request context; e is the Casbin enforcer; req is the
// request under authorization; roles are the session roles; clients carries the
// FHIR clients used to resolve the caller's researcher roles.
// Returns: a typed study error, or nil when the write may proceed.
func checkResearchStudyWrite(
	ctx context.Context,
	e *casbin.SyncedEnforcer,
	req rbacRequest,
	roles []string,
	clients rbacClients,
) error {
	if utils.ExtractResourceTypeFromPath(req.normalizedPath) != constvars.ResourceResearchStudy {
		return nil
	}
	if req.method != constvars.MethodPost && req.method != constvars.MethodPut {
		return nil
	}
	oc := studyWriteContext(e, req, roles)
	if oc == nil || oc.HasSuperadminRole {
		return nil
	}

	if err := ownership.ValidateCollaboratorIndex(req.resource); err != nil {
		if errors.Is(err, ownership.ErrCollaboratorIndexMismatch) {
			return &studyIndexMismatchError{err: err}
		}
		// An unparseable body is left to Blaze, which owns FHIR validation; the
		// principal-investigator rules below still apply.
	}
	if req.method == constvars.MethodPost {
		return checkResearchStudyPost(ctx, req, oc, clients)
	}
	return checkResearchStudyPut(ctx, req, oc, clients)
}

// studyWriteContext builds the ownership context for a ResearchStudy write from
// the session roles the policy allows for the method. It returns nil when no
// FHIR identity role is allowed (enforceRBAC then owns the denial). A Superadmin
// session short-circuits to a context carrying only the bypass flag.
//
// Parameters: e is the Casbin enforcer; req is the request; roles are the
// session roles.
// Returns: the caller's ownership context, or nil.
func studyWriteContext(e *casbin.SyncedEnforcer, req rbacRequest, roles []string) *ownership.OwnershipContext {
	if hasRole(roles, constvars.KonsulinRoleSuperadmin) {
		oc := ownership.NewContext()
		oc.HasSuperadminRole = true
		return oc
	}
	oc := ownership.NewContext()
	allowed := false
	for _, role := range roles {
		if !isFHIRIdentityRole(role) || !allowedFor(e, role, req) {
			continue
		}
		allowed = true
		mergeRoleContext(oc, ownershipContextForRole(role, req.fhirIDForRole(role)))
	}
	if !allowed {
		return nil
	}
	return oc
}

// allowedFor reports whether the policy grants the role the request's method and
// path.
// Parameters: e is the Casbin enforcer; role is the session role; req is the request.
// Returns: true when the role is allowed.
func allowedFor(e *casbin.SyncedEnforcer, role string, req rbacRequest) bool {
	if e == nil {
		return false
	}
	return allowed(e, role, req.method, req.normalizedPath)
}

// mergeRoleContext folds one role's identity context into the caller's context.
// Parameters: dst is the destination context; src is the single-role context.
func mergeRoleContext(dst, src *ownership.OwnershipContext) {
	dst.HasPatientRole = dst.HasPatientRole || src.HasPatientRole
	dst.HasPractitionerRole = dst.HasPractitionerRole || src.HasPractitionerRole
	dst.HoldsPractitionerRole = dst.HoldsPractitionerRole || src.HoldsPractitionerRole
	for id := range src.PatientIDs {
		dst.AddPatientID(id)
	}
	for id := range src.PractitionerIDs {
		dst.AddPractitionerID(id)
	}
	for coding := range src.PractitionerRoleCodings {
		dst.PractitionerRoleCodings[coding] = struct{}{}
	}
}

// checkResearchStudyPost applies the create rule: the principalInvestigator must
// reference one of the caller's active researcher PractitionerRoles. The
// reference shape is checked before any FHIR lookup.
//
// Parameters: ctx is the request context; req is the POST request; oc is the
// caller's ownership context; clients supplies the PractitionerRole client.
// Returns: a studyWriteDeniedError, or nil when the create may proceed.
func checkResearchStudyPost(
	ctx context.Context,
	req rbacRequest,
	oc *ownership.OwnershipContext,
	clients rbacClients,
) error {
	pi := ownership.StudyPrincipalInvestigator(req.resource)
	if pi == "" {
		return &studyWriteDeniedError{err: fmt.Errorf(
			"%w: a new study must name a principalInvestigator", ownership.ErrStudyWriteForbidden)}
	}
	if !strings.HasPrefix(pi, constvars.ResourcePractitionerRole+"/") {
		return &studyWriteDeniedError{err: fmt.Errorf(
			"%w: principalInvestigator %q must reference a PractitionerRole", ownership.ErrStudyWriteForbidden, pi)}
	}
	if err := resolveResearcherRoles(ctx, clients.practitionerRole, practitionerIDOf(oc), oc); err != nil {
		return &studyWriteDeniedError{err: fmt.Errorf(
			"%w: cannot resolve the caller's researcher roles: %s", ownership.ErrStudyWriteForbidden, err)}
	}
	if err := ownership.ValidateStudyCreate(req.resource, oc); err != nil {
		return &studyWriteDeniedError{err: err}
	}
	return nil
}

// resolveResearcherRoles resolves the caller's active researcher
// PractitionerRoles (id plus organization id) into the ownership context. Roles
// that are inactive or do not carry the researcher coding are skipped.
//
// Parameters: ctx is the request context; client resolves PractitionerRoles by
// practitioner; practitionerID is the caller's Practitioner id; oc receives the
// resolved roles.
// Returns: an error when the lookup is impossible or fails (callers fail closed).
func resolveResearcherRoles(
	ctx context.Context,
	client contracts.PractitionerRoleFhirClient,
	practitionerID string,
	oc *ownership.OwnershipContext,
) error {
	if client == nil {
		return errors.New("practitioner role client is not configured")
	}
	if practitionerID == "" {
		return errors.New("caller has no practitioner identity")
	}
	roles, err := client.FindPractitionerRoleByPractitionerID(ctx, practitionerID)
	if err != nil {
		return err
	}
	for _, role := range roles {
		if !role.Active || !hasResearcherCoding(role.Code) {
			continue
		}
		oc.AddResearcherRole(role.ID, bareOrganizationID(role.Organization.Reference))
	}
	return nil
}

// hasResearcherCoding reports whether a PractitionerRole's codes carry the
// researcher practitioner-role coding.
// Parameters: codes are the role's CodeableConcepts.
// Returns: true when the researcher coding is present.
func hasResearcherCoding(codes []fhir_dto.CodeableConcept) bool {
	for _, concept := range codes {
		for _, coding := range concept.Coding {
			if coding.System == constvars.FhirPractitionerRoleSystemHL7 &&
				coding.Code == constvars.FhirPractitionerRoleCodeResearcher {
				return true
			}
		}
	}
	return false
}

// bareOrganizationID strips the "Organization/" prefix from a role's
// organization reference.
// Parameters: ref is the reference value.
// Returns: the bare Organization id ("" when unset).
func bareOrganizationID(ref string) string {
	return strings.TrimPrefix(ref, constvars.ResourceOrganization+"/")
}

// practitionerIDOf returns the single Practitioner id in an ownership context.
// Parameters: oc is the caller's ownership context.
// Returns: the Practitioner id, or "" when absent.
func practitionerIDOf(oc *ownership.OwnershipContext) string {
	for id := range oc.PractitionerIDs {
		return id
	}
	return ""
}
