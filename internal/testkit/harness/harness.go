// Package harness boots the real Konsulin HTTP stack for scenario tests: the
// chi router and middleware chain from routers.SetupRoutes, the real Casbin
// policy from resources/, miniredis, a fake Blaze FHIR server and the fake
// SuperTokens session reader. Each App is independent so tests may run in
// parallel. Production code must never import this package.
package harness

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/konsulin-care/konsulin-api/internal/app/config"
	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/middlewares"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/routers"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/konsulin-care/konsulin-api/internal/pkg/utils"
	"github.com/konsulin-care/konsulin-api/internal/testkit"
	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"
	"github.com/konsulin-care/konsulin-api/resources"

	"github.com/alicebob/miniredis/v2"
	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	fileadapter "github.com/casbin/casbin/v2/persist/file-adapter"
	"github.com/go-chi/chi/v5"
	"go.uber.org/zap"
)

const defaultSuperadminAPIKey = "test-superadmin-api-key"

// Option configures one App before it is built.
type Option func(*options)

type options struct {
	identities      map[string]testkit.Identity
	patientIDs      map[string]string
	practitionerIDs map[string]string
	blaze           *blazefake.Server
	gateway         contracts.GatewayStatus
}

// WithIdentity registers (or replaces) one fake session identity.
// Parameters: name is the identity name used by App.As, id the identity data.
// Returns: the option.
func WithIdentity(name string, id testkit.Identity) Option {
	return func(o *options) { o.identities[name] = id }
}

// WithPatientID maps a SuperTokens user id to a Patient FHIR resource id so the
// real middleware resolves the session's FHIR identity.
// Parameters: uid is the SuperTokens user id, fhirID the Patient resource id.
// Returns: the option.
func WithPatientID(uid, fhirID string) Option {
	return func(o *options) { o.patientIDs[uid] = fhirID }
}

// WithPractitionerID maps a SuperTokens user id to a Practitioner FHIR resource
// id so the real middleware resolves the session's FHIR identity.
// Parameters: uid is the SuperTokens user id, fhirID the Practitioner id.
// Returns: the option.
func WithPractitionerID(uid, fhirID string) Option {
	return func(o *options) { o.practitionerIDs[uid] = fhirID }
}

// WithBlaze injects a pre-built fake Blaze server (for example to seed data
// before the app boots). Without it NewApp starts a strict fake.
// Parameters: server is the fake to use.
// Returns: the option.
func WithBlaze(server *blazefake.Server) Option {
	return func(o *options) { o.blaze = server }
}

// WithGateway sets the gateway status the federation-dependent routes
// consult per request. Pass a *testkit.GatewayStatus to keep the status
// mutable after the app boots (for example to switch it to disabled).
// Parameters: status is the gateway status to publish.
// Returns: the option.
func WithGateway(status contracts.GatewayStatus) Option {
	return func(o *options) { o.gateway = status }
}

// App is one isolated instance of the real HTTP stack plus its fakes.
type App struct {
	// T is the owning test.
	T *testing.T
	// Router is the real chi router wired by routers.SetupRoutes.
	Router *chi.Mux
	// Config is the real internal configuration used to boot the router.
	Config *config.InternalConfig
	// Middlewares is the real middleware set (with the fakes injected).
	Middlewares *middlewares.Middlewares
	// Sessions is the fake SuperTokens session reader.
	Sessions *testkit.SessionReader
	// Blaze is the fake FHIR server behind FHIR.BaseUrl.
	Blaze *blazefake.Server
	// Redis is the miniredis instance backing the app.
	Redis *miniredis.Miniredis
	// Webhooks is the fake gateway webhook client.
	Webhooks *testkit.WebhookClient
	// Gateway is the mutable gateway status RequireGateway routes consult.
	Gateway *testkit.GatewayStatus
	// Sender is the process-wide fake magic-link sender shared by every App.
	// Because the production auth controller and the SuperTokens SDK are
	// process-wide singletons (sync.Once), they bind a single sender for the
	// whole binary; sharing it keeps capture independent of App boot order.
	// Serial tests must call Reset() before asserting on captured inputs, and
	// parallel tests must not assert exact counts.
	Sender *testkit.MagicLinkSender
}

// NewApp builds the full router with the real middleware chain and Casbin
// policy, miniredis, a fake Blaze server and the fake session reader.
// Parameters: t is the owning test; opts customise identities, FHIR ids or the
// Blaze fake.
// Returns: the ready-to-use App.
func NewApp(t *testing.T, opts ...Option) *App {
	t.Helper()
	o := newOptions()
	for _, opt := range opts {
		opt(o)
	}
	blaze := o.blaze
	if blaze == nil {
		blaze = blazefake.NewStrict(t)
	}
	redis := miniredis.RunT(t)
	reader := testkit.NewSessionReader(o.identities)
	logger := zap.NewNop()
	cfg := newConfig(blaze.URL() + "/fhir")
	mw := &middlewares.Middlewares{
		Log:                    logger,
		InternalConfig:         cfg,
		Enforcer:               newEnforcer(t),
		Sessions:               reader,
		HTTPClient:             &http.Client{Timeout: 15 * time.Second},
		PatientFhirClient:      &fakePatientClient{byUID: o.patientIDs},
		PractitionerFhirClient: &fakePractitionerClient{byUID: o.practitionerIDs},
	}
	sender := sharedSender()
	// The fake core keeps the real auth usecase in-process: no SuperTokens
	// core is contacted and the sender receives every magic link.
	ensureTestSuperTokens(sender)
	webhooks := testkit.NewWebhookClient()
	gatewayStatus := mutableGatewayStatus(o.gateway)
	ctrls := wireCore(cfg, logger, mw, redis, sender)
	applyGateway(&ctrls, wireGateway(cfg, logger, redis, webhooks, gatewayStatus))
	router := chi.NewRouter()
	routers.SetupRoutes(router, cfg, logger, mw, ctrls)
	return &App{
		T:           t,
		Router:      router,
		Config:      cfg,
		Middlewares: mw,
		Sessions:    reader,
		Blaze:       blaze,
		Redis:       redis,
		Webhooks:    webhooks,
		Gateway:     gatewayStatus,
		Sender:      sender,
	}
}

var (
	sharedSenderOnce sync.Once
	sharedSenderInst *testkit.MagicLinkSender
)

// sharedSender returns the one process-wide capturing magic-link sender. The
// production auth controller and the SuperTokens SDK are initialised exactly
// once per process, so every App must observe the same sender regardless of
// boot order.
// Returns: the shared fake sender.
func sharedSender() *testkit.MagicLinkSender {
	sharedSenderOnce.Do(func() {
		sharedSenderInst = testkit.NewMagicLinkSender()
	})
	return sharedSenderInst
}

// mutableGatewayStatus wraps the configured gateway status in the mutable
// fake the app publishes, so tests may switch the gateway state after boot.
// Parameters: status is the configured status (nil means disabled).
// Returns: the mutable status.
func mutableGatewayStatus(status contracts.GatewayStatus) *testkit.GatewayStatus {
	if mutable, ok := status.(*testkit.GatewayStatus); ok && mutable != nil {
		return mutable
	}
	if status == nil {
		return &testkit.GatewayStatus{}
	}
	return &testkit.GatewayStatus{
		EnabledValue:  status.Enabled(),
		EnrolledValue: status.Enrolled(),
	}
}

// newOptions returns the default identity and FHIR id maps.
func newOptions() *options {
	o := &options{
		identities:      map[string]testkit.Identity{},
		patientIDs:      map[string]string{},
		practitionerIDs: map[string]string{},
		gateway:         testkit.EnrolledGateway(),
	}
	o.identities[constvars.KonsulinRoleGuest] = testkit.Identity{
		UserID: "guest-user",
		Roles:  []string{constvars.KonsulinRoleGuest},
	}
	o.identities[constvars.KonsulinRolePatient] = testkit.Identity{
		UserID:     "patient-user",
		Roles:      []string{constvars.KonsulinRolePatient},
		ActiveRole: constvars.KonsulinRolePatient,
	}
	o.identities[constvars.KonsulinRolePractitioner] = testkit.Identity{
		UserID:     "practitioner-user",
		Roles:      []string{constvars.KonsulinRolePractitioner},
		ActiveRole: constvars.KonsulinRolePractitioner,
	}
	o.patientIDs["patient-user"] = "patient-1"
	o.practitionerIDs["practitioner-user"] = "practitioner-1"
	return o
}

// newConfig builds a minimal but complete InternalConfig for the router.
// Parameters: fhirBaseURL is the fake Blaze base URL including /fhir.
// Returns: the configuration.
func newConfig(fhirBaseURL string) *config.InternalConfig {
	return &config.InternalConfig{
		App: config.App{
			Env:                       "test",
			EndpointPrefix:            "api",
			Version:                   "v1",
			FrontendDomain:            "http://localhost:3000",
			SuperadminAPIKey:          defaultSuperadminAPIKey,
			MaxRequests:               10000,
			SuperadminAPIKeyRateLimit: 10000,
		},
		FHIR: config.AppFHIR{BaseUrl: fhirBaseURL},
		Gateway: config.AppGateway{
			AutomationPartyID: "automation-party",
		},
		Supertoken: config.AppSupertoken{
			KonsulinTenantID: "public",
		},
	}
}

// newEnforcer builds the enforcer from the embedded Casbin model and the real
// policy stored in the repository root, and registers the same pathMatch
// function as middlewares.NewMiddlewares.
// Parameters: t is the owning test.
// Returns: the synced enforcer.
func newEnforcer(t *testing.T) *casbin.SyncedEnforcer {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("harness: cannot resolve source path")
	}
	root := filepath.Join(filepath.Dir(thisFile), "..", "..", "..")
	rbacModel, err := model.NewModelFromString(resources.RBACModel)
	if err != nil {
		t.Fatalf("harness: parse RBAC model: %v", err)
	}
	adapter := fileadapter.NewAdapter(filepath.Join(root, "resources", "rbac_policy.csv"))
	enforcer, err := casbin.NewSyncedEnforcer(rbacModel, adapter)
	if err != nil {
		t.Fatalf("harness: load RBAC policy: %v", err)
	}
	enforcer.AddFunction("pathMatch", func(args ...interface{}) (interface{}, error) {
		if len(args) != 2 {
			return false, nil
		}
		requestPath, ok1 := args[0].(string)
		policyPath, ok2 := args[1].(string)
		if !ok1 || !ok2 {
			return false, nil
		}
		return utils.PathMatch(requestPath, policyPath), nil
	})
	return enforcer
}

// fakePatientClient resolves Patient resources from an in-memory uid map. It
// embeds the interface so unimplemented methods fail loudly if ever used.
type fakePatientClient struct {
	contracts.PatientFhirClient
	byUID map[string]string
}

// FindPatientByIdentifier resolves the identifier's uid to a Patient.
// Parameters: identifier is "system|uid" (or a bare uid).
// Returns: zero or one Patient and a nil error.
func (c *fakePatientClient) FindPatientByIdentifier(_ context.Context, identifier string) ([]fhir_dto.Patient, error) {
	uid := identifier
	if idx := strings.LastIndex(identifier, "|"); idx >= 0 {
		uid = identifier[idx+1:]
	}
	if id, ok := c.byUID[uid]; ok {
		return []fhir_dto.Patient{{ID: id}}, nil
	}
	return nil, nil
}

// FindPatientByID resolves a Patient by resource id.
// Parameters: id is the Patient resource id.
// Returns: the Patient, or an error when unknown.
func (c *fakePatientClient) FindPatientByID(_ context.Context, id string) (*fhir_dto.Patient, error) {
	return findResource(c.byUID, id, "patient", func(found string) fhir_dto.Patient {
		return fhir_dto.Patient{ID: found}
	})
}

// fakePractitionerClient resolves Practitioner resources from a uid map.
type fakePractitionerClient struct {
	contracts.PractitionerFhirClient
	byUID map[string]string
}

// FindPractitionerByIdentifier resolves the identifier value to a Practitioner.
// Parameters: system is ignored, value is the uid.
// Returns: zero or one Practitioner and a nil error.
func (c *fakePractitionerClient) FindPractitionerByIdentifier(_ context.Context, _, value string) ([]fhir_dto.Practitioner, error) {
	if id, ok := c.byUID[value]; ok {
		return []fhir_dto.Practitioner{{ID: id}}, nil
	}
	return nil, nil
}

// FindPractitionerByID resolves a Practitioner by resource id.
// Parameters: id is the Practitioner resource id.
// Returns: the Practitioner, or an error when unknown.
func (c *fakePractitionerClient) FindPractitionerByID(_ context.Context, id string) (*fhir_dto.Practitioner, error) {
	return findResource(c.byUID, id, "practitioner", func(found string) fhir_dto.Practitioner {
		return fhir_dto.Practitioner{ID: found}
	})
}

// findResource resolves the FHIR resource id mapped from a uid and wraps it in
// the resource type built by newResource.
// Parameters: byUID maps uid to FHIR resource id; id is the resource id; kind
// names the resource in the not-found error; newResource builds the resource.
// Returns: the built resource, or an error when the id is unknown.
func findResource[T any](byUID map[string]string, id, kind string, newResource func(string) T) (*T, error) {
	for _, resourceID := range byUID {
		if resourceID == id {
			resource := newResource(resourceID)
			return &resource, nil
		}
	}
	return nil, fmt.Errorf("harness: %s %q not found", kind, id)
}
