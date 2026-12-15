package harness

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"time"

	"github.com/konsulin-care/konsulin-api/internal/app/config"
	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/controllers"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/middlewares"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/routers"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/auth"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/organization"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/privacy"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/slot"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/users"
	bundle "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/bundle"
	organizationsFhir "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/organizations"
	patientsFhir "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/patients"
	practitionerRoleFhir "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/practitioner_role"
	practitioners "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/practitioners"
	privacyFhir "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/privacy"
	questionnaireResponsesFhir "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/questionnaire_responses"
	scheduleFhir "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/schedules"
	slotFhir "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/slots"
	"github.com/konsulin-care/konsulin-api/internal/app/services/shared/locker"
	redisKonsulin "github.com/konsulin-care/konsulin-api/internal/app/services/shared/redis"
	"github.com/konsulin-care/konsulin-api/internal/testkit"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/supertokens/supertokens-golang/ingredients/emaildelivery"
	"github.com/supertokens/supertokens-golang/recipe/passwordless"
	"github.com/supertokens/supertokens-golang/recipe/passwordless/plessmodels"
	"github.com/supertokens/supertokens-golang/recipe/session"
	"github.com/supertokens/supertokens-golang/supertokens"
	"go.uber.org/zap"
)

const (
	// fakeCoreUserID is the SuperTokens user id served by the fake core.
	fakeCoreUserID = "fake-core-user"
	// coreTenant is the tenant id used by the fake core routes.
	coreTenant = "public"
	// testAppName is the SuperTokens app name used by the harness.
	testAppName = "konsulin-test"
	// testAPIDomain is the SuperTokens API domain used by the harness.
	testAPIDomain = "http://localhost:3001"
	// testWebsiteDomain is the SuperTokens website domain used by the harness.
	testWebsiteDomain = "http://localhost:3000"
	// statusKey is the response field carrying a SuperTokens status.
	statusKey = "status"
)

var (
	fakeCoreOnce sync.Once
	fakeCoreURL  string
	testInitOnce sync.Once
)

// wireCore builds the real auth, schedule, organization and privacy usecases
// and controllers on top of the app's fakes (fake Blaze, miniredis, capturing
// magic-link sender). It mirrors cmd/http/main.go but skips the production
// SuperTokens initialisation and the gateway federation wiring.
// Parameters: cfg is the internal config, logger the app logger, mw the
// already-built middlewares, redis the miniredis instance and sender the
// capturing magic-link sender.
// Returns: the controllers to mount on the router.
func wireCore(
	cfg *config.InternalConfig,
	logger *zap.Logger,
	mw *middlewares.Middlewares,
	miniRedis *miniredis.Miniredis,
	sender *testkit.MagicLinkSender,
) routers.Controllers {
	ensureFakeCore()
	client := redis.NewClient(&redis.Options{Addr: miniRedis.Addr()})
	redisRepository := redisKonsulin.NewRedisRepository(client, logger)
	lockService := locker.NewLockService(redisRepository, logger)

	patientClient := patientsFhir.NewPatientFhirClient(cfg.FHIR.BaseUrl, logger)
	practitionerClient := practitioners.NewPractitionerFhirClient(cfg.FHIR.BaseUrl, logger)
	practitionerRoleClient := practitionerRoleFhir.NewPractitionerRoleFhirClient(cfg.FHIR.BaseUrl, logger)
	organizationClient := organizationsFhir.NewOrganizationFhirClient(cfg.FHIR.BaseUrl, logger)
	scheduleClient := scheduleFhir.NewScheduleFhirClient(cfg.FHIR.BaseUrl, logger)
	slotClient := slotFhir.NewSlotFhirClient(cfg.FHIR.BaseUrl, logger)
	questionnaireClient := questionnaireResponsesFhir.NewQuestionnaireResponseFhirClient(cfg.FHIR.BaseUrl, logger)
	bundleClient := bundle.NewBundleFhirClient(cfg.FHIR.BaseUrl, logger)

	userUsecase := users.NewUserFHIRInitializer(users.UserFHIRInitializerDeps{
		PatientFhirClient:          patientClient,
		PractitionerFhirClient:     practitionerClient,
		PractitionerRoleFhirClient: practitionerRoleClient,
		RedisRepository:            redisRepository,
		InternalConfig:             cfg,
		Logger:                     logger,
		LockerService:              lockService,
	})

	driverCfg := fakeDriverConfig()
	authUsecase, err := auth.NewAuthUsecase(auth.AuthUsecaseDeps{
		RedisRepository:                 redisRepository,
		PatientFhirClient:               mw.PatientFhirClient,
		PractitionerFhirClient:          mw.PractitionerFhirClient,
		QuestionnaireResponseFhirClient: questionnaireClient,
		BundleFhirClient:                bundleClient,
		UserUsecase:                     userUsecase,
		MagicLinkDelivery:               sender,
		InternalConfig:                  cfg,
		DriverConfig:                    driverCfg,
		Logger:                          logger,
	})
	if err != nil {
		panic("harness: build auth usecase: " + err.Error())
	}

	slotUsecase := slot.NewSlotUsecase(slot.SlotUsecaseDeps{
		Schedules:         scheduleClient,
		Locker:            lockService,
		Slots:             slotClient,
		PractitionerRoles: practitionerRoleClient,
		Practitioner:      practitionerClient,
		Bundles:           bundleClient,
		Config:            cfg,
		Logger:            logger,
	})
	orgUsecase := organization.NewOrganizationUsecase(
		practitionerClient, practitionerRoleClient, organizationClient,
		bundleClient, cfg, logger,
	)
	purgeUsecase := privacy.NewPatientDataPurger(
		privacyFhir.NewPurgeFhirClient(cfg.FHIR.BaseUrl, logger),
		bundleClient,
		users.NewUserAccountDeleter(logger),
		logger,
	)

	return routers.Controllers{
		Auth:         controllers.NewAuthController(logger, authUsecase, cfg),
		Schedule:     controllers.NewScheduleController(slotUsecase, logger),
		Organization: controllers.NewOrganizationController(logger, orgUsecase),
		Purge:        controllers.NewPurgeController(purgeUsecase, mw, logger),
	}
}

// fakeDriverConfig builds the SuperTokens driver config pointing at the fake
// core so the real auth usecase never contacts a real SuperTokens core.
// Returns: the driver config.
func fakeDriverConfig() *config.DriverConfig {
	ensureFakeCore()
	return &config.DriverConfig{
		Supertoken: config.Supertoken{
			ApiBasePath:     "/auth",
			WebsiteBasePath: "/auth",
			ConnectionURI:   fakeCoreURL,
			AppName:         testAppName,
			ApiDomain:       testAPIDomain,
			WebsiteDomain:   testWebsiteDomain,
		},
	}
}

// ensureTestSuperTokens initialises the SuperTokens SDK against the fake core
// with an email-delivery override bound to the capturing sender. It runs once
// per process and never contacts a real SuperTokens core.
// Parameters: sender is the sender that receives magic-link payloads.
func ensureTestSuperTokens(sender contracts.MagicLinkSender) {
	ensureFakeCore()
	testInitOnce.Do(func() {
		err := supertokens.Init(supertokens.TypeInput{
			AppInfo: supertokens.AppInfo{
				AppName:       testAppName,
				APIDomain:     testAPIDomain,
				WebsiteDomain: testWebsiteDomain,
			},
			Supertokens: &supertokens.ConnectionInfo{ConnectionURI: fakeCoreURL},
			RecipeList: []supertokens.Recipe{
				passwordless.Init(plessmodels.TypeInput{
					FlowType:           "MAGIC_LINK",
					ContactMethodEmail: plessmodels.ContactMethodEmailConfig{Enabled: true},
					EmailDelivery:      senderDelivery(sender),
				}),
				session.Init(nil),
			},
		})
		if err != nil {
			panic("harness: initialise SuperTokens against the fake core: " + err.Error())
		}
	})
}

// senderDelivery builds the email-delivery override that forwards passwordless
// magic links to the capturing sender.
// Parameters: sender is the capturing sender.
// Returns: the email delivery config.
func senderDelivery(sender contracts.MagicLinkSender) *emaildelivery.TypeInput {
	return &emaildelivery.TypeInput{
		Override: func(original emaildelivery.EmailDeliveryInterface) emaildelivery.EmailDeliveryInterface {
			fallback := *original.SendEmail
			(*original.SendEmail) = func(input emaildelivery.EmailType, userContext supertokens.UserContext) error {
				login := input.PasswordlessLogin
				if login == nil || login.UrlWithLinkCode == nil {
					return fallback(input, userContext)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				return sender.SendMagicLink(ctx, contracts.SendMagicLinkInput{
					URL:   *login.UrlWithLinkCode,
					Email: login.Email,
				})
			}
			return original
		},
	}
}

// ensureFakeCore starts the process-wide fake SuperTokens core once.
func ensureFakeCore() {
	fakeCoreOnce.Do(func() {
		server := httptest.NewServer(fakeCoreHandler())
		fakeCoreURL = server.URL
	})
}

// fakeCoreHandler serves the minimal SuperTokens core surface the passwordless
// email magic-link flow needs.
// Returns: the HTTP handler.
func fakeCoreHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/apiversion", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"versions": []string{"3.1"}})
	})
	mux.HandleFunc("/"+coreTenant+"/recipe/user", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("email") == "" {
			writeJSON(w, map[string]any{statusKey: "UNKNOWN_USER"})
			return
		}
		writeJSON(w, map[string]any{statusKey: "OK", "user": fakeCoreUser(r.URL.Query().Get("email"))})
	})
	mux.HandleFunc("/"+coreTenant+"/recipe/signinup/code", func(w http.ResponseWriter, _ *http.Request) {
		now := time.Now().UnixMilli()
		writeJSON(w, map[string]any{
			"preAuthSessionId": "pre-auth-test",
			"codeId":           "code-test",
			"deviceId":         "device-test",
			"userInputCode":    "123456",
			"linkCode":         "link-test",
			"codeLifetime":     900000,
			"timeCreated":      now,
		})
	})
	mux.HandleFunc("/"+coreTenant+"/recipe/signinup/code/consume", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			statusKey:        "OK",
			"createdNewUser": false,
			"user":           fakeCoreUser("patient@example.com"),
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{statusKey: "OK"})
	})
	return mux
}

// fakeCoreUser builds the SuperTokens user shape the SDK decodes.
// Parameters: email is the user's email address.
// Returns: the JSON-ready user object.
func fakeCoreUser(email string) map[string]any {
	return map[string]any{
		"id":         fakeCoreUserID,
		"email":      email,
		"timeJoined": time.Now().UnixMilli(),
		"tenantIds":  []string{coreTenant},
	}
}

// writeJSON writes a JSON response with status 200.
// Parameters: w is the response writer, body the payload.
func writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(body)
}
