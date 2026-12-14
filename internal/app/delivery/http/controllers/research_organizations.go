package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/konsulin-care/konsulin-api/internal/app/services/core/researchers"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
	"github.com/konsulin-care/konsulin-api/internal/pkg/utils"
)

// researchOrganizationsRequest is the POST /research/organizations body. It
// carries only client-keyed descriptions; the server builds every FHIR body.
type researchOrganizationsRequest struct {
	// Organizations lists the organizations the study form wants stored.
	Organizations []researchers.OrganizationCreateInput `json:"organizations"`
}

// OrganizationCreator stores or resolves the study-party organizations a
// research study form references. *researchers.Usecase satisfies it in
// production wiring; the narrower capability keeps the researcher directory
// seam backward compatible for existing implementations.
type OrganizationCreator interface {
	// CreateOrganizations stores or resolves the client-keyed organizations.
	CreateOrganizations(ctx context.Context, inputs []researchers.OrganizationCreateInput) (*researchers.OrganizationCreateResult, error)
}

// CreateOrganizations serves POST /api/v1/research/organizations (Researcher):
// it decodes the client-keyed batch, stores or resolves every organization and
// answers the raw {"resolved":{key:id}} JSON with 200 — never the
// {success,message,data} envelope. A missing session, a non-Researcher caller
// or a disabled directory fails closed before the directory runs.
// Parameters: w receives the raw answer; r carries the batch, the caller uid
// and roles. Never panics.
func (ctrl *ResearchController) CreateOrganizations(w http.ResponseWriter, r *http.Request) {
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
	creator, ok := ctrl.Researchers.(OrganizationCreator)
	if !ok {
		utils.BuildErrorResponse(log, w, researchUnavailable())
		return
	}
	var body researchOrganizationsRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		utils.BuildErrorResponse(log, w, exceptions.ErrCannotParseJSON(err))
		return
	}
	result, err := creator.CreateOrganizations(r.Context(), body.Organizations)
	if err != nil {
		utils.BuildErrorResponse(log, w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(result)
}
