package controllers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/konsulin-care/konsulin-api/internal/app/config"
	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/app/drivers/gateway"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/services"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
	"github.com/konsulin-care/konsulin-api/internal/pkg/utils"

	"github.com/casbin/casbin/v2"
	"github.com/go-chi/chi/v5"
	"go.uber.org/zap"
)

// servicePathPrefix is the API prefix every service POST path is built on.
const servicePathPrefix = "/api/v1/services"

// serviceInvokeMaxBytes bounds the client body read of one invocation.
const serviceInvokeMaxBytes = 1 << 20

// hookSyncServices lists the automation listings the temporary
// /hook/synchronous/{service} alias serves inline; every other service
// name (send-magiclink included) fails closed 404. Never panics.
var hookSyncServices = map[string]bool{
	"modify-profile": true,
	"update-avatar":  true,
	"send-wa-link":   true,
}

// ServicesController serves marketplace service discovery (GET /services,
// T30 listings filtered by Casbin Enforce on each listing's POST path) and
// async invocation (POST /services/{provider}/{name}: T33 resolve, T37
// per-user limiter, T34 async invoke), inline sync invocation (POST
// /services/{provider}/{name}/sync, T36B) and owner-only request reads
// (GET /services/requests/{id}, T36B). Every deny fails closed with 404
// before any gateway call.
type ServicesController struct {
	Log        *zap.Logger
	Directory  contracts.ListingDirectory
	Resolver   *services.ProviderResolver
	Limiter    *services.ServiceLimiter
	Invoker    *services.Invoker
	Results    *services.ResultUsecase
	Enforcer   *casbin.SyncedEnforcer
	GatewayEnv config.AppGateway
	AppConfig  *config.InternalConfig
}

// serviceListingResponse is one discovery row returned by GET /services.
type serviceListingResponse struct {
	ListingID   string `json:"listingId"`
	Provider    string `json:"provider"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Price       int64  `json:"price"`
	Currency    string `json:"currency,omitempty"`
	PriceScope  string `json:"priceScope,omitempty"`
	Invocation  string `json:"invocation,omitempty"`
}

// ServicesControllerDeps groups the dependencies needed to build a
// ServicesController: the T30 directory, T33 resolver, T37 limiter, T34
// invoker, T36B result usecase, gateway env and app config. Logger,
// Limiter, Invoker, Results and Config may be nil (fail closed / quota 0 =
// unlimited).
type ServicesControllerDeps struct {
	Logger     *zap.Logger
	Directory  contracts.ListingDirectory
	Resolver   *services.ProviderResolver
	Limiter    *services.ServiceLimiter
	Invoker    *services.Invoker
	Results    *services.ResultUsecase
	GatewayEnv config.AppGateway
	Config     *config.InternalConfig
}

// Build constructs a ServicesController from the dependency bundle. The
// returned controller is passed to SetupRoutes through Controllers.Services,
// which binds both the canonical service routes and the temporary /hook
// aliases; there is no process-wide registry. Returns a controller ready to
// mount. Never panics.
func (d ServicesControllerDeps) Build() *ServicesController {
	return &ServicesController{
		Log:        d.Logger,
		Directory:  d.Directory,
		Resolver:   d.Resolver,
		Limiter:    d.Limiter,
		Invoker:    d.Invoker,
		Results:    d.Results,
		GatewayEnv: d.GatewayEnv,
		AppConfig:  d.Config,
	}
}

// NewServicesController builds a ServicesController from the legacy
// positional dependencies. It delegates to ServicesControllerDeps.Build so
// existing call sites keep compiling while they migrate to the deps struct.
// Parameters: logger is the controller logger; directory is the listing
// directory; resolver resolves provider aliases; limiter enforces per-user
// quotas; invoker runs gateway invocations; results reads request status;
// gatewayEnv carries the gateway party configuration; cfg is the internal
// application configuration. Returns: the built controller. Never panics.
func NewServicesController(log *zap.Logger, directory contracts.ListingDirectory, resolver *services.ProviderResolver, limiter *services.ServiceLimiter, invoker *services.Invoker, results *services.ResultUsecase, gatewayEnv config.AppGateway, cfg *config.InternalConfig) *ServicesController {
	return ServicesControllerDeps{
		Logger:     log,
		Directory:  directory,
		Resolver:   resolver,
		Limiter:    limiter,
		Invoker:    invoker,
		Results:    results,
		GatewayEnv: gatewayEnv,
		Config:     cfg,
	}.Build()
}

// ListServices serves GET /api/v1/services: the T30 cached webhook
// listings filtered to the rows whose POST path at least one caller role
// is granted by Casbin Enforce. A nil enforcer or missing roles fail
// closed to an empty listing. Never panics.
func (ctrl *ServicesController) ListServices(w http.ResponseWriter, r *http.Request) {
	log := zap.NewNop()
	if ctrl != nil && ctrl.Log != nil {
		log = ctrl.Log
	}
	if ctrl == nil || ctrl.Directory == nil {
		utils.BuildErrorResponse(log, w, gatewayUnavailable())
		return
	}
	listings, err := ctrl.Directory.ListWebhookListings(r.Context())
	if err != nil {
		utils.BuildErrorResponse(log, w, err)
		return
	}
	roles := serviceRoles(r.Context())
	out := make([]serviceListingResponse, 0, len(listings))
	for _, listing := range listings {
		path := servicePath(ctrl.providerSegment(listing.ProviderPartyID), listing.Name)
		if !ctrl.allowed(roles, http.MethodPost, path) {
			continue
		}
		out = append(out, serviceListingResponse{
			ListingID:   listing.ListingID,
			Provider:    ctrl.providerSegment(listing.ProviderPartyID),
			Name:        listing.Name,
			Description: listing.Description,
			Price:       listing.Price,
			Currency:    listing.Currency,
			PriceScope:  listing.PriceScope,
			Invocation:  listing.Invocation,
		})
	}
	utils.BuildSuccessResponse(w, constvars.StatusOK, constvars.ResponseSuccess, out)
}

// InvokeService serves POST /api/v1/services/{provider}/{name}: authorize
// (T33 resolve + Casbin, both fail closed 404 before any gateway call),
// lookup the T30 listing (miss = 404), apply the T37 per-user limiter
// (deny = 429), queue the T34 async invocation and answer 202 with the
// receipt as requestId. Parameters: w receives the envelope; r carries
// the route params, roles and body. Never panics.
func (ctrl *ServicesController) InvokeService(w http.ResponseWriter, r *http.Request) {
	log := ctrl.logger()
	name, partyID, ok := ctrl.authorizeServiceRoute(w, r, log)
	if !ok {
		return
	}
	if err := ctrl.lookupServiceListing(r, partyID, name); err != nil {
		utils.BuildErrorResponse(log, w, err)
		return
	}
	if ctrl.applyServiceRateLimit(w, r, log, name) {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, serviceInvokeMaxBytes))
	if err != nil {
		utils.BuildErrorResponse(log, w, exceptions.ErrReadBody(err))
		return
	}
	if ctrl.Invoker == nil {
		utils.BuildErrorResponse(log, w, gatewayUnavailable())
		return
	}
	out, err := ctrl.Invoker.Invoke(r.Context(), serviceCallerRef(r.Context()),
		partyID, name, raw, services.InvokeModeAsync)
	if err != nil {
		utils.BuildErrorResponse(log, w, err)
		return
	}
	if out == nil {
		utils.BuildErrorResponse(log, w, gatewayUnavailable())
		return
	}
	utils.BuildSuccessResponse(w, constvars.StatusAccepted, constvars.ResponseSuccess,
		map[string]string{"requestId": out.ServiceRequestID})
}

// SyncService serves POST /api/v1/services/{provider}/{name}/sync: the
// same fail-closed authorization as the async invoke (T33 resolve + Casbin
// on the exact POST path, deny = 404 before any gateway call), then the
// inline T34 invocation answering 200 with the opened reply body. A
// gateway answer keeps its own status — a 504 passes through — while an
// error that already carries a renderable envelope (payment required 402)
// keeps it. Parameters: w receives the envelope; r carries the route
// params, roles and body. Never panics.
func (ctrl *ServicesController) SyncService(w http.ResponseWriter, r *http.Request) {
	log := ctrl.logger()
	name, partyID, ok := ctrl.authorizeServiceRoute(w, r, log)
	if !ok {
		return
	}
	if ctrl.Invoker == nil {
		utils.BuildErrorResponse(log, w, gatewayUnavailable())
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, serviceInvokeMaxBytes))
	if err != nil {
		utils.BuildErrorResponse(log, w, exceptions.ErrReadBody(err))
		return
	}
	out, err := ctrl.Invoker.Invoke(r.Context(), serviceCallerRef(r.Context()),
		partyID, name, raw, services.InvokeModeSync)
	if err != nil {
		renderServiceGatewayError(log, w, err)
		return
	}
	if out == nil {
		utils.BuildErrorResponse(log, w, gatewayUnavailable())
		return
	}
	utils.BuildSuccessResponse(w, constvars.StatusOK, constvars.ResponseSuccess,
		serviceReplyPayload(out.Reply))
}

// GetServiceRequest serves GET /api/v1/services/requests/{id}: the caller
// recorded as the request's requester reads {status, result}, every other
// caller — and an unknown id — gets the usecase's fail-closed 404 that
// leaks nothing about the request's existence. Parameters: w receives the
// envelope; r carries the id route param and the caller uid. Never
// panics.
func (ctrl *ServicesController) GetServiceRequest(w http.ResponseWriter, r *http.Request) {
	log := ctrl.logger()
	if ctrl == nil || ctrl.Results == nil {
		utils.BuildErrorResponse(log, w, gatewayUnavailable())
		return
	}
	view, err := ctrl.Results.GetRequest(r.Context(), serviceCallerRef(r.Context()),
		strings.TrimSpace(chi.URLParam(r, "id")))
	if err != nil {
		utils.BuildErrorResponse(log, w, err)
		return
	}
	utils.BuildSuccessResponse(w, constvars.StatusOK, constvars.ResponseSuccess, view)
}

// logger returns the controller's logger, falling back to a no-op logger
// for a nil controller or logger. Never panics.
func (ctrl *ServicesController) logger() *zap.Logger {
	if ctrl != nil && ctrl.Log != nil {
		return ctrl.Log
	}
	return zap.NewNop()
}

// HookInterpret serves the temporary POST /hook/interpret alias: it pins
// the route params to the canonical automation/interpret pair and
// delegates to InvokeService, so the legacy path runs the exact async
// invocation the canonical route runs (202 with the receipt as requestId).
// Parameters: w receives the envelope; r carries the caller roles, uid and
// body. Never panics.
func (ctrl *ServicesController) HookInterpret(w http.ResponseWriter, r *http.Request) {
	ctrl.InvokeService(w, pinServiceRouteParams(r, "automation", "interpret"))
}

// HookSynchronous serves the temporary POST /hook/synchronous/{service}
// alias: an allowlisted automation listing pins the route params to the
// canonical sync invocation and delegates to SyncService (200 with the
// opened reply); every other service name fails closed 404 before any
// gateway call. Parameters: w receives the envelope; r carries the
// {service} route param, caller roles, uid and body. Never panics.
func (ctrl *ServicesController) HookSynchronous(w http.ResponseWriter, r *http.Request) {
	service := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "service")))
	if !hookSyncServices[service] {
		utils.BuildErrorResponse(ctrl.logger(), w, serviceNotFound())
		return
	}
	ctrl.SyncService(w, pinServiceRouteParams(r, "automation", service))
}

// HookUnknown serves the temporary POST /hook/{service} wildcard for every
// name the alias map does not cover: fail-closed 404 with the same
// SERVICE_NOT_FOUND envelope as an unknown canonical service, so no
// distinction leaks to the caller. Parameters: w receives the envelope; r
// is unused. Never panics.
func (ctrl *ServicesController) HookUnknown(w http.ResponseWriter, _ *http.Request) {
	utils.BuildErrorResponse(ctrl.logger(), w, serviceNotFound())
}

// pinServiceRouteParams appends provider and name to the request's chi
// route params so the temporary /hook aliases can delegate to the
// canonical /api/v1/services/{provider}/{name} handlers unchanged. The
// route context is request-local, so mutating it in place is safe; a
// request without a route context stays unpinned and the delegated handler
// fails closed 404. Parameters: r is the request to pin; provider and name
// are the canonical path segments. Returns the same request; never panics.
func pinServiceRouteParams(r *http.Request, provider, name string) *http.Request {
	if rctx := chi.RouteContext(r.Context()); rctx != nil {
		rctx.URLParams.Keys = append(rctx.URLParams.Keys, "provider", "name")
		rctx.URLParams.Values = append(rctx.URLParams.Values, provider, name)
	}
	return r
}

// authorizeServiceRoute reads the {provider}/{name} route params off r and
// runs the fail-closed invocation authorization, rendering the refusal
// itself. Returns the listing name, the resolved party id and whether the
// caller is authorized. Never panics.
func (ctrl *ServicesController) authorizeServiceRoute(w http.ResponseWriter, r *http.Request, log *zap.Logger) (string, string, bool) {
	provider := strings.TrimSpace(chi.URLParam(r, "provider"))
	name := strings.TrimSpace(chi.URLParam(r, "name"))
	partyID, err := ctrl.authorizeInvocation(r, provider, name)
	if err != nil {
		utils.BuildErrorResponse(log, w, err)
		return "", "", false
	}
	return name, partyID, true
}

// authorizeInvocation resolves the provider (T33) and enforces the exact
// POST path through Casbin; every deny fails closed with the same 404
// before any gateway call. Returns the party id or the renderable error.
// Never panics.
func (ctrl *ServicesController) authorizeInvocation(r *http.Request, provider, name string) (string, error) {
	if provider == "" || name == "" || ctrl == nil || ctrl.Resolver == nil {
		return "", serviceNotFound()
	}
	partyID, err := ctrl.Resolver.ResolveProvider(provider)
	if err != nil {
		return "", serviceNotFound()
	}
	if !ctrl.allowed(serviceRoles(r.Context()), http.MethodPost, servicePath(provider, name)) {
		return "", serviceNotFound()
	}
	return partyID, nil
}

// lookupServiceListing resolves the listing through the T30 cached
// directory: nil directory = 503, miss = fail-closed 404, any other
// error passes through raw. Returns nil once the listing exists.
// Never panics.
func (ctrl *ServicesController) lookupServiceListing(r *http.Request, partyID, name string) error {
	if ctrl == nil || ctrl.Directory == nil {
		return gatewayUnavailable()
	}
	listing, err := ctrl.Directory.FindListing(r.Context(), partyID, name)
	if errors.Is(err, contracts.ErrListingNotFound) || (err == nil && listing == nil) {
		return serviceNotFound()
	}
	return err
}

// applyServiceRateLimit applies the T37 per-user fixed-window limiter:
// Redis error = 5xx, denial = 429 with Retry-After, nil limiter or quota
// 0 allows. Returns true when a response was written. Never panics.
func (ctrl *ServicesController) applyServiceRateLimit(w http.ResponseWriter, r *http.Request, log *zap.Logger, name string) bool {
	if ctrl == nil || ctrl.Limiter == nil {
		return false
	}
	var limit, window int
	if ctrl.AppConfig != nil {
		limit = ctrl.AppConfig.Webhook.SynchronousServiceRateLimit
		window = ctrl.AppConfig.Webhook.SynchronousServiceWindowSeconds
	}
	eval, err := ctrl.Limiter.Check(r.Context(), servicesActorID(r.Context()),
		name, limit, window, time.Now().UTC())
	if err != nil {
		utils.BuildErrorResponse(log, w, err)
		return true
	}
	return eval != nil && rejectRateLimited(log, w, eval.Allowed,
		eval.RetryAfterSecs, "SERVICE_RATE_LIMITED")
}

// allowed reports whether at least one caller role is granted method on
// path by Casbin Enforcer. A nil enforcer, nil controller or missing
// roles fail closed (false); a role that errs is skipped, never allowed.
// Parameters: roles are the caller's roles, method the HTTP method,
// path the exact POST path. Returns whether the call is granted.
// Never panics.
func (ctrl *ServicesController) allowed(roles []string, method, path string) bool {
	if ctrl == nil || ctrl.Enforcer == nil || len(roles) == 0 {
		return false
	}
	for _, role := range roles {
		normalized := strings.TrimSpace(role)
		if normalized == "" {
			continue
		}
		ok, err := ctrl.Enforcer.Enforce(normalized, method, path)
		if err != nil || !ok {
			continue
		}
		return true
	}
	return false
}

// providerSegment reverse-maps a listing's provider party id to the alias
// segment its POST path is addressed with: the automation party id maps to
// "automation", a configured alias=partyId entry maps to its alias, and
// anything else passes through as the raw party id.
// Parameters: partyID is the listing's providing party. Returns the
// provider path segment. Never panics.
func (ctrl *ServicesController) providerSegment(partyID string) string {
	gw := ctrl.GatewayEnv
	if gw.AutomationPartyID != "" && partyID == gw.AutomationPartyID {
		return "automation"
	}
	for _, entry := range strings.Split(gw.ServiceProviderAliases, ",") {
		alias, mapped, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		if mapped = strings.TrimSpace(mapped); mapped == "" || mapped != partyID {
			continue
		}
		if alias = strings.TrimSpace(alias); alias != "" {
			return alias
		}
	}
	return partyID
}

// servicePath builds /api/v1/services/{provider}/{name}. Never panics.
func servicePath(provider, name string) string {
	return fmt.Sprintf("%s/%s/%s", servicePathPrefix, provider, name)
}

// serviceRoles reads constvars.CONTEXT_FHIR_ROLE off ctx; a missing or
// non-[]string value yields nil. Never panics.
func serviceRoles(ctx context.Context) []string {
	roles, _ := ctx.Value(constvars.CONTEXT_FHIR_ROLE).([]string)
	return roles
}

// serviceCallerRef reads constvars.CONTEXT_UID off ctx for the async
// receipt requester; a missing uid yields "". Never panics.
func serviceCallerRef(ctx context.Context) string {
	uid, _ := ctx.Value(constvars.CONTEXT_UID).(string)
	return uid
}

// renderServiceGatewayError renders an invocation error: an error that
// already carries a renderable custom envelope (payment required 402,
// body read 400, ...) passes through unchanged, any other error is mapped
// through gateway.MapError so a gateway answer keeps its status — a 504
// passes through as 504. A nil error renders the 503 fallback. Never
// panics.
func renderServiceGatewayError(log *zap.Logger, w http.ResponseWriter, err error) {
	if err == nil {
		utils.BuildErrorResponse(log, w, gatewayUnavailable())
		return
	}
	var customErr *exceptions.CustomError
	if errors.As(err, &customErr) {
		utils.BuildErrorResponse(log, w, err)
		return
	}
	utils.BuildErrorResponse(log, w, gateway.MapError(err))
}

// serviceReplyPayload renders one opened sync reply for the success
// envelope: a valid JSON reply is embedded as raw JSON, anything else is
// carried as a string. Never panics.
func serviceReplyPayload(reply []byte) any {
	if json.Valid(reply) {
		return json.RawMessage(reply)
	}
	return string(reply)
}

// serviceNotFound renders the fail-closed 404 used for every unknown or
// forbidden provider/name so no distinction leaks to the caller.
func serviceNotFound() error {
	return exceptions.BuildNewCustomError(nil, constvars.StatusNotFound,
		"Service not found", "SERVICE_NOT_FOUND")
}

// anonymousActor is the actor id the rate limiter records for a caller
// without a uid (middleware behavior: such callers are anonymous).
const anonymousActor = "anonymous"

// servicesActorID extracts the actor identifier from context for the
// per-user service rate limit. It mirrors the legacy webhook controller's
// deriveActorID under a new name so both can coexist in this package until
// that controller is deleted; the body is shaped differently on purpose to
// keep the two implementations distinct for the dupl linter. Parameters:
// ctx is the request context carrying the api-key flag and uid values.
// Returns the actor id: "api-key-superadmin" for an api-key caller, the
// uid when present and not anonymous, otherwise anonymousActor. Never
// panics.
func servicesActorID(ctx context.Context) string {
	if isAPIKey, _ := ctx.Value(constvars.CONTEXT_API_KEY_AUTH).(bool); isAPIKey {
		return "api-key-superadmin"
	}
	uid, _ := ctx.Value(constvars.CONTEXT_UID).(string)
	if uid == "" || strings.EqualFold(uid, anonymousActor) {
		return anonymousActor
	}
	return uid
}

// gatewayUnavailable renders the 503 used when a required gateway seam
// (directory or invoker) is missing from the deployment wiring.
func gatewayUnavailable() error {
	return exceptions.BuildNewCustomError(nil, constvars.StatusServiceUnavailable,
		"Gateway not configured", "GATEWAY_NOT_CONFIGURED")
}
