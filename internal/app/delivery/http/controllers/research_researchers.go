package controllers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/konsulin-care/konsulin-api/internal/app/services/core/researchers"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
	"github.com/konsulin-care/konsulin-api/internal/pkg/utils"
)

// ResearcherDirectory resolves and registers collaborating researchers for
// the research study form; *researchers.Usecase satisfies it in production
// wiring.
type ResearcherDirectory interface {
	// Lookup resolves a researcher by email for the research study form.
	Lookup(ctx context.Context, email string) (*researchers.LookupResult, error)
	// Invite registers or invites a collaborating researcher idempotently.
	Invite(ctx context.Context, input researchers.InviteInput) (*researchers.InviteResult, error)
}

// WithResearchers installs the researcher directory seam and returns the
// same controller so wiring stays a single expression.
// Parameters: dir resolves and registers collaborating researchers.
// Returns the controller to mount. Never panics.
func (ctrl *ResearchController) WithResearchers(dir ResearcherDirectory) *ResearchController {
	if ctrl == nil {
		return ctrl
	}
	ctrl.Researchers = dir
	return ctrl
}

// LookupResearcher serves GET /api/v1/research/researchers?email=<email>
// (Researcher): it resolves the researcher by email and answers the raw
// LookupResult JSON with 200 — never the {success,message,data} envelope.
// A missing session, a non-Researcher caller, a disabled directory or a
// blank email fails closed before the directory runs.
// Parameters: w receives the raw answer; r carries the email query, the
// caller uid and roles. Never panics.
func (ctrl *ResearchController) LookupResearcher(w http.ResponseWriter, r *http.Request) {
	log := ctrl.logger()
	uid, _ := r.Context().Value(constvars.CONTEXT_UID).(string)
	if uid == "" || strings.EqualFold(uid, "anonymous") {
		utils.BuildErrorResponse(log, w, exceptions.ErrSupertokensSessionMissing(nil))
		return
	}
	if !researchHasRole(r, constvars.KonsulinRoleResearcher) {
		utils.BuildErrorResponse(log, w, researchForbidden())
		return
	}
	if ctrl == nil || ctrl.Researchers == nil {
		utils.BuildErrorResponse(log, w, researchUnavailable())
		return
	}
	email := strings.TrimSpace(r.URL.Query().Get("email"))
	if email == "" {
		utils.BuildErrorResponse(log, w, exceptions.ErrInputValidation(fmt.Errorf("email is required")))
		return
	}
	result, err := ctrl.Researchers.Lookup(r.Context(), email)
	if err != nil {
		utils.BuildErrorResponse(log, w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(result)
}
