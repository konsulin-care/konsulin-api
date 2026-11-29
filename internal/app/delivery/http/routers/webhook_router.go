package routers

import (
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/controllers"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/middlewares"

	"github.com/go-chi/chi/v5"
)

// attachWebhookRouter binds the temporary T38 /hook aliases to the
// ServicesController passed in by the caller: POST /hook/interpret runs
// the async automation/interpret invocation, POST
// /hook/synchronous/{service} runs the inline invocation for the
// allowlisted automation listings, POST /hook/{service} fails closed 404
// for every other name, and GET /service-request/{id}/result serves the
// owner-only result view. POST /callback/service-request and the legacy
// WebhookController bindings are gone: this file's purpose is now solely
// the temporary /hook aliases. The alias routes are not wrapped in
// RequireGateway (this call site carries no gateway status); the handlers
// fail closed on their own when a gateway seam is missing.
//
// The Enforcer is not assigned here: attachServicesRouter wires it onto the
// same controller instance, and duplicating that write would race across
// parallel router setups.
//
// Parameters: router is the chi subrouter the routes register on; mw is
// the middleware stack (unused for enforcement here, kept for signature
// symmetry); svc is the services controller (nil tolerable: the routes stay
// unregistered and chi answers 404). Returns: nothing; never panics.
func attachWebhookRouter(router chi.Router, mw *middlewares.Middlewares, svc *controllers.ServicesController) {
	if svc == nil {
		// No ServicesController supplied (zero-value wiring): the alias
		// routes stay unregistered and chi answers 404 for every /hook path.
		return
	}

	// POST /hook/interpret -> async automation/interpret
	router.Post("/hook/interpret", svc.HookInterpret)

	// POST /hook/synchronous/{modify-profile|update-avatar|send-wa-link}
	// -> sync automation listing; any other name fails closed 404.
	router.Post("/hook/synchronous/{service}", svc.HookSynchronous)

	// POST /hook/{service} -> fail-closed 404 for every unmapped name.
	router.Post("/hook/{service}", svc.HookUnknown)

	// GET /service-request/{id}/result -> owner-only result view.
	router.Get("/service-request/{id}/result", svc.GetServiceRequest)
}
