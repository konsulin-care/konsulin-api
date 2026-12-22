package controllers

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/konsulin-care/konsulin-api/internal/app/services/core/researchers"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
	"github.com/konsulin-care/konsulin-api/internal/pkg/utils"
)

// researcherInviteRequest is the POST /research/researchers body. It never
// carries the caller uid: the caller always comes from the session.
type researcherInviteRequest struct {
	// Email is the researcher email to register or invite.
	Email string `json:"email"`
	// Name is the display name applied only when a Practitioner is created.
	Name string `json:"name"`
	// Organizations lists the organizations the researcher collaborates with.
	Organizations []researchers.OrganizationInput `json:"organizations"`
}

// InviteResearcher serves POST /api/v1/research/researchers (Researcher): it
// decodes the invite body, forces the caller uid from the session and answers
// the raw InviteResult JSON with 200 — never the {success,message,data}
// envelope. Use case errors (400 validation, 422 unknown organization) are
// passed through utils.BuildErrorResponse unchanged; malformed JSON answers
// ErrCannotParseJSON and a missing session, a non-Researcher caller or a
// disabled directory fails closed before the directory runs.
// Parameters: w receives the raw answer; r carries the invite body, the caller
// uid and roles. Never panics.
func (ctrl *ResearchController) InviteResearcher(w http.ResponseWriter, r *http.Request) {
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
	var body researcherInviteRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		utils.BuildErrorResponse(log, w, exceptions.ErrCannotParseJSON(err))
		return
	}
	result, err := ctrl.Researchers.Invite(r.Context(), researchers.InviteInput{
		CallerUID:     uid,
		Email:         body.Email,
		Name:          body.Name,
		Organizations: body.Organizations,
	})
	if err != nil {
		utils.BuildErrorResponse(log, w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(result)
}
