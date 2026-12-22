package routers

import (
	"time"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/controllers"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/middlewares"

	"github.com/go-chi/chi/v5"
)

// attachResearchRouter mounts the research databank HTTP surface.
// The researcher lookup and invite routes register on the plain router with
// an independent per-caller rate limit each, so standalone mode keeps working;
// POST /research/studies/{id}/withdraw also registers on the plain router (the
// session chain already carries the caller uid and roles, and the handler
// enforces Patient plus fail-closed collaborators itself). The researcher and
// cross-party export routes sit behind RequireGateway, so standalone mode
// (gateway disabled or party not enrolled) answers 503 before any handler runs.
// Role checks (Patient, Researcher) live in the handlers. A nil controller
// leaves every route unregistered so chi answers 404.
//
// Parameters: router is the chi subrouter the routes register on; mw provides
// the per-caller limiter and its configuration (nil skips the extra limiter);
// ctrls is the research controller (nil tolerable: the routes stay
// unregistered); status is the gateway enrollment status RequireGateway
// consults per request.
// Returns: nothing; never panics.
func attachResearchRouter(router chi.Router, mw *middlewares.Middlewares, ctrls *controllers.ResearchController, status contracts.GatewayStatus) {
	if ctrls == nil {
		return
	}
	attachResearcherRoutes(router, mw, ctrls)
	router.Post("/research/studies/{id}/withdraw", ctrls.WithdrawStudy)
	r := router.With(middlewares.RequireGateway(status))
	r.Post("/research/requests", ctrls.RequestExport)
	r.Get("/research/requests", ctrls.ListRequests)
	r.Post("/federation/research/exports", ctrls.ReceiveExport)
	r.Get("/federation/research/exports/downloads/{token}", ctrls.DownloadExport)
}

// attachResearcherRoutes registers the collaborating-researcher lookup, invite
// and study-party organization routes with an independent per-caller rate limit
// each. The limiter is skipped when the middleware set or its configuration is
// absent so the routes still work in a minimal standalone wiring.
// Parameters: router is the chi subrouter, mw the middleware set, ctrls the
// research controller.
// Returns: nothing; never panics.
func attachResearcherRoutes(router chi.Router, mw *middlewares.Middlewares, ctrls *controllers.ResearchController) {
	if mw == nil || mw.InternalConfig == nil {
		router.Get("/research/researchers", ctrls.LookupResearcher)
		router.Post("/research/researchers", ctrls.InviteResearcher)
		router.Post("/research/organizations", ctrls.CreateOrganizations)
		return
	}
	research := mw.InternalConfig.Research
	router.With(mw.PerCallerLimit(research.ResearcherLookupRateLimit, time.Minute)).
		Get("/research/researchers", ctrls.LookupResearcher)
	router.With(mw.PerCallerLimit(research.ResearcherInviteRateLimit, time.Minute)).
		Post("/research/researchers", ctrls.InviteResearcher)
	router.With(mw.PerCallerLimit(research.ResearcherInviteRateLimit, time.Minute)).
		Post("/research/organizations", ctrls.CreateOrganizations)
}
