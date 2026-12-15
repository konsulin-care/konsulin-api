package harness

import (
	"github.com/konsulin-care/konsulin-api/internal/app/config"
	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/controllers"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/routers"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/payments"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/referrals"
	servicesCore "github.com/konsulin-care/konsulin-api/internal/app/services/core/services"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/slot"
	bundle "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/bundle"
	invoicesFhir "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/invoices"
	patientsFhir "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/patients"
	practitionerRoleFhir "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/practitioner_role"
	practitioners "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/practitioners"
	scheduleFhir "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/schedules"
	serviceRequestsFhir "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/service_requests"
	slotFhir "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/slots"
	"github.com/konsulin-care/konsulin-api/internal/app/services/shared/locker"
	redisKonsulin "github.com/konsulin-care/konsulin-api/internal/app/services/shared/redis"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_http_client"
	"github.com/konsulin-care/konsulin-api/internal/testkit"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// wireGateway builds the real payment, federation, services, referral and
// research controllers on top of the app's fake gateway webhook client, the
// configured gateway status and the fake Blaze FHIR server. The gateway
// webhook fake carries the async and inline invocation seams; the payment,
// listing and referral ticket seams it does not implement stay nil, so those
// handlers fail closed while RequireGateway still gates every route.
// Parameters: cfg is the internal config, logger the app logger, miniRedis
// the miniredis instance, webhooks the fake gateway client and status the
// gateway status RequireGateway consults.
// Returns: the controllers to merge into the router's controller set.
func wireGateway(
	cfg *config.InternalConfig,
	logger *zap.Logger,
	miniRedis *miniredis.Miniredis,
	webhooks *testkit.WebhookClient,
	status contracts.GatewayStatus,
) routers.Controllers {
	fhirBase := cfg.FHIR.BaseUrl
	client := redis.NewClient(&redis.Options{Addr: miniRedis.Addr()})
	redisRepository := redisKonsulin.NewRedisRepository(client, logger)
	lockService := locker.NewLockService(redisRepository, logger)

	patientClient := patientsFhir.NewPatientFhirClient(fhirBase, logger)
	practitionerClient := practitioners.NewPractitionerFhirClient(fhirBase, logger)
	practitionerRoleClient := practitionerRoleFhir.NewPractitionerRoleFhirClient(fhirBase, logger)
	scheduleClient := scheduleFhir.NewScheduleFhirClient(fhirBase, logger)
	slotClient := slotFhir.NewSlotFhirClient(fhirBase, logger)
	bundleClient := bundle.NewBundleFhirClient(fhirBase, logger)
	invoiceClient := invoicesFhir.NewInvoiceFhirClient(fhirBase, logger)
	serviceRequestClient := serviceRequestsFhir.NewServiceRequestFhirClient(fhirBase, logger)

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
	resolver := servicesCore.NewProviderResolver(&cfg.Gateway)
	gatewayDeps := payments.GatewayDeps{
		Webhooks:          webhooks,
		ResolveProvider:   resolver.ResolveProvider,
		OwnPartyID:        cfg.Gateway.PartyID,
		AutomationPartyID: cfg.Gateway.AutomationPartyID,
	}
	paymentUsecase := payments.NewPaymentUsecase(payments.PaymentUsecaseDeps{
		InternalConfig:             cfg,
		PatientFhirClient:          patientClient,
		PractitionerFhirClient:     practitionerClient,
		InvoiceFhirClient:          invoiceClient,
		PractitionerRoleFhirClient: practitionerRoleClient,
		SlotFhirClient:             slotClient,
		ScheduleFhirClient:         scheduleClient,
		BundleFhirClient:           bundleClient,
		SlotUsecase:                slotUsecase,
		Gateway:                    gatewayDeps,
		Logger:                     logger,
	})

	recorder := servicesCore.NewFHIRServiceRequestRecorder(serviceRequestClient)
	invoker := servicesCore.NewInvoker(webhooks, nil, recorder)
	limiter := servicesCore.NewServiceLimiter(redisRepository)
	results := servicesCore.NewResultUsecase(serviceRequestClient, &cfg.Gateway, logger)
	servicesController := controllers.ServicesControllerDeps{
		Logger:     logger,
		Resolver:   resolver,
		Limiter:    limiter,
		Invoker:    invoker,
		Results:    results,
		GatewayEnv: cfg.Gateway,
		Config:     cfg,
	}.Build()

	fhirClient := fhir_http_client.New(logger)
	referralUsecase := controllers.NewReferralUsecase(
		referrals.NewSender(referrals.SenderDeps{
			Directory:   referrals.NewDirectory(fhirClient, fhirBase, logger),
			FHIRClient:  fhirClient,
			FHIRBaseURL: fhirBase,
			Logger:      logger,
		}),
		referrals.NewReceiver(referrals.ReceiverDeps{
			FHIRClient:  fhirClient,
			FHIRBaseURL: fhirBase,
			Logger:      logger,
		}),
		referrals.NewConfirmer(referrals.ConfirmerDeps{
			FHIRClient:  fhirClient,
			FHIRBaseURL: fhirBase,
			Logger:      logger,
		}),
		fhirClient, fhirBase, logger,
	)

	return routers.Controllers{
		Payment:    controllers.NewPaymentController(logger, paymentUsecase),
		Federation: controllers.NewFederationController(logger),
		Services:   servicesController,
		Referral:   controllers.NewReferralController(logger, referralUsecase),
		Research:   controllers.NewResearchController(logger, nil, nil, nil),
		Gateway:    status,
	}
}

// applyGateway merges the gateway-backed controllers into the core
// controller set the router consumes.
// Parameters: ctrls is the controller set to update, gateway the controllers
// built by wireGateway.
// Returns: nothing; the set is updated in place.
func applyGateway(ctrls *routers.Controllers, gateway routers.Controllers) {
	ctrls.Payment = gateway.Payment
	ctrls.Federation = gateway.Federation
	ctrls.Services = gateway.Services
	ctrls.Referral = gateway.Referral
	ctrls.Research = gateway.Research
	ctrls.Gateway = gateway.Gateway
}
