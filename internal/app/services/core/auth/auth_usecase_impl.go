package auth

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/konsulin-care/konsulin-api/internal/app/config"
	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/app/models"
	bundleSvc "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/bundle"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/dto/requests"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/konsulin-care/konsulin-api/internal/pkg/utils"

	"github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/supertokens/supertokens-golang/ingredients/emaildelivery"
	"github.com/supertokens/supertokens-golang/ingredients/smsdelivery"
	"github.com/supertokens/supertokens-golang/recipe/passwordless"
	"github.com/supertokens/supertokens-golang/recipe/userroles"
	"go.uber.org/zap"
)

type authUsecase struct {
	RedisRepository                 contracts.RedisRepository
	RoleRepository                  contracts.RoleRepository
	UserFHIRInitializer             contracts.UserFHIRInitializer
	PatientFhirClient               contracts.PatientFhirClient
	PractitionerFhirClient          contracts.PractitionerFhirClient
	QuestionnaireResponseFhirClient contracts.QuestionnaireResponseFhirClient
	BundleFhirClient                bundleSvc.BundleFhirClient
	MinioStorage                    contracts.Storage
	MagicLinkDelivery               contracts.MagicLinkSender
	InternalConfig                  *config.InternalConfig
	DriverConfig                    *config.DriverConfig
	Roles                           map[string]*models.Role
	Log                             *zap.Logger
}

var (
	authUsecaseInstance contracts.AuthUsecase
	onceAuthUsecase     sync.Once
	authUsecaseError    error
)

// AuthUsecaseDeps groups the dependencies required to build the auth usecase.
type AuthUsecaseDeps struct {
	RedisRepository                 contracts.RedisRepository
	PatientFhirClient               contracts.PatientFhirClient
	PractitionerFhirClient          contracts.PractitionerFhirClient
	QuestionnaireResponseFhirClient contracts.QuestionnaireResponseFhirClient
	BundleFhirClient                bundleSvc.BundleFhirClient
	UserUsecase                     contracts.UserFHIRInitializer
	MagicLinkDelivery               contracts.MagicLinkSender
	InternalConfig                  *config.InternalConfig
	DriverConfig                    *config.DriverConfig
	Logger                          *zap.Logger
}

// NewAuthUsecase builds the process-wide auth usecase singleton from deps.
// Parameters: deps groups every dependency the usecase needs.
// Returns: the shared auth usecase and any initialisation error.
func NewAuthUsecase(deps AuthUsecaseDeps) (contracts.AuthUsecase, error) {
	onceAuthUsecase.Do(func() {
		instance := &authUsecase{
			RedisRepository:                 deps.RedisRepository,
			PatientFhirClient:               deps.PatientFhirClient,
			PractitionerFhirClient:          deps.PractitionerFhirClient,
			QuestionnaireResponseFhirClient: deps.QuestionnaireResponseFhirClient,
			BundleFhirClient:                deps.BundleFhirClient,
			UserFHIRInitializer:             deps.UserUsecase,
			MagicLinkDelivery:               deps.MagicLinkDelivery,
			InternalConfig:                  deps.InternalConfig,
			DriverConfig:                    deps.DriverConfig,
			Roles:                           make(map[string]*models.Role),
			Log:                             deps.Logger,
		}

		authUsecaseInstance = instance
	})

	return authUsecaseInstance, authUsecaseError
}

func (uc *authUsecase) CreateMagicLink(ctx context.Context, request *requests.SupertokenPasswordlessCreateMagicLink) error {
	hasPhone := strings.TrimSpace(request.Phone) != ""
	hasEmail := strings.TrimSpace(request.Email) != ""

	if hasPhone && !hasEmail {
		if !uc.gatewayConfigured() {
			return exceptions.BuildNewCustomError(nil, constvars.StatusServiceUnavailable,
				"WhatsApp login requires the federation gateway. Configure APP_GATEWAY_URL to enable phone login.",
				"GATEWAY_NOT_CONFIGURED")
		}
		return uc.handlePhoneMagicLink(ctx, request)
	}

	return uc.handleEmailMagicLink(ctx, request)
}

func (uc *authUsecase) handlePhoneMagicLink(ctx context.Context, request *requests.SupertokenPasswordlessCreateMagicLink) error {
	start := time.Now()
	requestID, _ := ctx.Value(constvars.CONTEXT_REQUEST_ID_KEY).(string)
	phoneDigits := utils.NormalizePhoneDigits(request.Phone)

	if err := utils.ValidateInternationalPhoneDigits(phoneDigits); err != nil {
		return err
	}

	plessResponse, err := passwordless.SignInUpByPhoneNumber(uc.InternalConfig.Supertoken.KonsulinTenantID, phoneDigits, utils.CoreCallContext())
	if err != nil {
		return logAndCreateLinkError(uc.Log, "Failed to create user account (phone)", requestID, err, start)
	}

	inviteLink, err := passwordless.CreateMagicLinkByPhoneNumber(uc.InternalConfig.Supertoken.KonsulinTenantID, phoneDigits, utils.CoreCallContext())
	if err != nil {
		return logAndCreateLinkError(uc.Log, "Failed to generate magic link (phone)", requestID, err, start)
	}

	if request.RedirectToPath != "" {
		inviteLink = utils.AppendRedirectToMagicLink(inviteLink, request.RedirectToPath)
	}

	if err := assignMagicLinkRoles(ctx, uc, requestID, plessResponse.User.ID, request.Roles, start); err != nil {
		return err
	}

	if _, err := initializeMagicLinkFHIR(ctx, initializeMagicLinkFHIRInput{
		Uc:               uc,
		RequestID:        requestID,
		SuperTokenUserID: plessResponse.User.ID,
		Roles:            request.Roles,
		Email:            request.Email,
		Phone:            phoneDigits,
		OrganizationID:   request.OrganizationID,
		Start:            start,
	}); err != nil {
		return err
	}

	if err := passwordless.SendSms(smsdelivery.SmsType{
		PasswordlessLogin: &smsdelivery.PasswordlessLoginType{
			UrlWithLinkCode: &inviteLink,
			PhoneNumber:     phoneDigits,
		},
	}); err != nil {
		return logAndCreateLinkError(uc.Log, "Failed to send magic link (phone)", requestID, err, start)
	}

	uc.Log.Info("Magic link creation completed successfully (phone)",
		zap.String(constvars.LoggingRequestIDKey, requestID),
		zap.String("phone", phoneDigits),
		zap.Strings(constvars.LoggingRolesKey, request.Roles),
		zap.Duration(constvars.LoggingDurationKey, time.Since(start)),
		zap.Bool(constvars.LoggingSuccessKey, true),
	)
	return nil
}

func (uc *authUsecase) handleEmailMagicLink(ctx context.Context, request *requests.SupertokenPasswordlessCreateMagicLink) error {
	start := time.Now()
	requestID, _ := ctx.Value(constvars.CONTEXT_REQUEST_ID_KEY).(string)

	plessResponse, err := passwordless.SignInUpByEmail(uc.InternalConfig.Supertoken.KonsulinTenantID, request.Email, utils.CoreCallContext())
	if err != nil {
		return logAndCreateLinkError(uc.Log, "Failed to create user account", requestID, err, start)
	}

	inviteLink, err := passwordless.CreateMagicLinkByEmail(uc.InternalConfig.Supertoken.KonsulinTenantID, request.Email, utils.CoreCallContext())
	if err != nil {
		return logAndCreateLinkError(uc.Log, "Failed to generate magic link", requestID, err, start)
	}

	if request.RedirectToPath != "" {
		inviteLink = utils.AppendRedirectToMagicLink(inviteLink, request.RedirectToPath)
	}

	if err := assignMagicLinkRoles(ctx, uc, requestID, plessResponse.User.ID, request.Roles, start); err != nil {
		return err
	}

	initializeResources, err := initializeMagicLinkFHIR(ctx, initializeMagicLinkFHIRInput{
		Uc:               uc,
		RequestID:        requestID,
		SuperTokenUserID: plessResponse.User.ID,
		Roles:            request.Roles,
		Email:            request.Email,
		Phone:            "",
		OrganizationID:   request.OrganizationID,
		Start:            start,
	})
	if err != nil {
		return err
	}

	emailData := emaildelivery.EmailType{
		PasswordlessLogin: &emaildelivery.PasswordlessLoginType{
			Email:           request.Email,
			UrlWithLinkCode: &inviteLink,
		},
	}

	if err := passwordless.SendEmail(emailData); err != nil {
		return logAndCreateLinkError(uc.Log, "Failed to send magic link email", requestID, err, start)
	}

	uc.Log.Info("Magic link creation completed successfully (email)",
		zap.String(constvars.LoggingRequestIDKey, requestID),
		zap.String(constvars.LoggingEmailKey, request.Email),
		zap.Strings(constvars.LoggingRolesKey, request.Roles),
		zap.Duration(constvars.LoggingDurationKey, time.Since(start)),
		zap.Bool(constvars.LoggingSuccessKey, true),
		zap.String("initialized_resources_patient_id", initializeResources.PatientID),
		zap.String("initialized_resources_practitioner_id", initializeResources.PractitionerID),
		zap.Strings("initialized_resources_practitioner_role_ids", initializeResources.PractitionerRoleIDs),
	)
	return nil
}

// logAndCreateLinkError logs a magic link error with standard fields and returns it.
func logAndCreateLinkError(log *zap.Logger, msg, requestID string, err error, start time.Time) error {
	log.Error(msg,
		zap.String(constvars.LoggingRequestIDKey, requestID),
		zap.String(constvars.LoggingErrorTypeKey, "SuperTokens API"),
		zap.Duration(constvars.LoggingDurationKey, time.Since(start)),
		zap.Error(err),
	)
	return err
}

// logErrorAndReturn logs a standard error with request ID and returns the error.
func logErrorAndReturn(log *zap.Logger, requestID, msg string, err error) error {
	log.Error(msg,
		zap.String(constvars.LoggingRequestIDKey, requestID),
		zap.Error(err),
	)
	return err
}

// assignMagicLinkRoles assigns SuperTokens roles to a user during magic link creation.
func assignMagicLinkRoles(_ context.Context, uc *authUsecase, requestID, userID string, roles []string, start time.Time) error {
	for _, role := range roles {
		response, err := userroles.AddRoleToUser(uc.InternalConfig.Supertoken.KonsulinTenantID, userID, role, utils.CoreCallContext())
		if err != nil {
			_ = logAndCreateLinkError(uc.Log, "Failed to assign role to user", requestID, err, start)
			return err
		}
		if response.UnknownRoleError != nil {
			return fmt.Errorf("unknown role found when assigning role %s: %v", role, response.UnknownRoleError)
		}
	}
	return nil
}

// initializeMagicLinkFHIRInput groups parameters for initializeMagicLinkFHIR.
type initializeMagicLinkFHIRInput struct {
	Uc               *authUsecase
	RequestID        string
	SuperTokenUserID string
	Roles            []string
	Email            string
	Phone            string
	OrganizationID   string
	Start            time.Time
}

// initializeMagicLinkFHIR creates FHIR resources during magic link creation.
func initializeMagicLinkFHIR(ctx context.Context, in initializeMagicLinkFHIRInput) (*contracts.InitializeNewUserFHIRResourcesOutput, error) {
	input := &contracts.InitializeNewUserFHIRResourcesInput{
		Email:            in.Email,
		Phone:            in.Phone,
		SuperTokenUserID: in.SuperTokenUserID,
		OrganizationID:   in.OrganizationID,
	}
	input.ToogleByRoles(in.Roles)
	initCtx, cancel := context.WithDeadline(ctx, time.Now().Add(10*time.Second))
	defer cancel()
	res, err := in.Uc.UserFHIRInitializer.InitializeNewUserFHIRResources(initCtx, input)
	if err != nil {
		in.Uc.Log.Error("Failed to initialize FHIR resources during magic link creation",
			zap.String(constvars.LoggingRequestIDKey, in.RequestID),
			zap.String(constvars.LoggingErrorTypeKey, "FHIR initialization"),
			zap.Duration(constvars.LoggingDurationKey, time.Since(in.Start)),
			zap.Error(err),
		)
		return nil, err
	}
	return res, nil
}

// lookupFHIRResourceIDs finds patient and practitioner FHIR IDs for a SuperTokens user.
func lookupFHIRResourceIDs(ctx context.Context, uc *authUsecase, userID, requestID string) (patientIDs, practitionerIDs []string, err error) {
	identifier := fmt.Sprintf("%s|%s", constvars.FhirSupertokenSystemIdentifier, userID)

	patients, err := uc.PatientFhirClient.FindPatientByIdentifier(ctx, identifier)
	if err != nil {
		uc.Log.Error("authUsecase error finding patient by identifier",
			zap.String(constvars.LoggingRequestIDKey, requestID),
			zap.String("identifier", identifier),
			zap.Error(err),
		)
		return nil, nil, err
	}
	for _, p := range patients {
		if p.ID != "" {
			patientIDs = append(patientIDs, p.ID)
		}
	}

	practitioners, err := uc.PractitionerFhirClient.FindPractitionerByIdentifier(ctx, constvars.FhirSupertokenSystemIdentifier, userID)
	if err != nil {
		uc.Log.Error("authUsecase error finding practitioner by identifier",
			zap.String(constvars.LoggingRequestIDKey, requestID),
			zap.String("identifier", userID),
			zap.Error(err),
		)
		return nil, nil, err
	}
	for _, prac := range practitioners {
		if prac.ID != "" {
			practitionerIDs = append(practitionerIDs, prac.ID)
		}
	}
	return patientIDs, practitionerIDs, nil
}

func (uc *authUsecase) CreateAnonymousSession(ctx context.Context, existingToken string, forceNew bool) (*contracts.AnonymousSessionResult, error) {
	requestID, _ := ctx.Value(constvars.CONTEXT_REQUEST_ID_KEY).(string)
	uc.Log.Info("authUsecase.CreateAnonymousSession called",
		zap.String(constvars.LoggingRequestIDKey, requestID),
	)

	if !forceNew && strings.TrimSpace(existingToken) != "" {
		guestID, err := uc.parseAnonymousSessionToken(existingToken)
		if err == nil && guestID != "" {
			uc.Log.Info("authUsecase.CreateAnonymousSession reused existing token",
				zap.String(constvars.LoggingRequestIDKey, requestID),
				zap.String("guest_id", guestID),
			)
			return &contracts.AnonymousSessionResult{
				Token:   existingToken,
				GuestID: guestID,
				IsNew:   false,
			}, nil
		}
	}

	guestID := uuid.New().String()

	token, err := uc.createAnonymousSessionToken(guestID)
	if err != nil {
		return nil, logErrorAndReturn(uc.Log, requestID, "authUsecase.CreateAnonymousSession failed to create token", err)
	}

	uc.Log.Info("authUsecase.CreateAnonymousSession succeeded",
		zap.String(constvars.LoggingRequestIDKey, requestID),
		zap.String("guest_id", guestID),
		zap.String("role", constvars.KonsulinRoleGuest),
	)

	return &contracts.AnonymousSessionResult{
		Token:   token,
		GuestID: guestID,
		IsNew:   true,
	}, nil
}

func (uc *authUsecase) ClaimAnonymousResources(ctx context.Context, supertokensUserID string, roles []string, anonToken string) (*contracts.ClaimAnonymousResourcesOutput, error) {
	requestID, _ := ctx.Value(constvars.CONTEXT_REQUEST_ID_KEY).(string)
	uc.Log.Info("authUsecase.ClaimAnonymousResources called",
		zap.String(constvars.LoggingRequestIDKey, requestID),
	)

	if strings.TrimSpace(supertokensUserID) == "" {
		return nil, exceptions.ErrSupertokensSessionMissing(nil)
	}

	if strings.TrimSpace(anonToken) == "" {
		return nil, exceptions.ErrAnonymousTokenMissing(nil)
	}

	guestID, err := uc.parseAnonymousSessionToken(anonToken)
	if err != nil || guestID == "" {
		uc.Log.Info("authUsecase.ClaimAnonymousResources invalid anon token",
			zap.String(constvars.LoggingRequestIDKey, requestID),
		)
		return &contracts.ClaimAnonymousResourcesOutput{}, nil
	}

	ownerRef, err := uc.resolveOwnerReferenceBySupertokensID(ctx, supertokensUserID, roles)
	if err != nil {
		return nil, logErrorAndReturn(uc.Log, requestID, "authUsecase.ClaimAnonymousResources error resolving owner reference", err)
	}

	responses, err := uc.QuestionnaireResponseFhirClient.FindQuestionnaireResponsesByIdentifier(ctx, constvars.AnonymousSessionIdentifierSystem, guestID)
	if err != nil {
		return nil, logErrorAndReturn(uc.Log, requestID, "authUsecase.ClaimAnonymousResources error fetching questionnaire responses", err)
	}

	entries, refs := buildClaimEntries(responses, ownerRef, guestID)

	if len(entries) == 0 {
		return &contracts.ClaimAnonymousResourcesOutput{}, nil
	}

	bundle := map[string]any{
		"resourceType": "Bundle",
		"type":         "transaction",
		"entry":        entries,
	}

	if _, err := uc.BundleFhirClient.PostTransactionBundle(ctx, bundle); err != nil {
		return nil, logErrorAndReturn(uc.Log, requestID, "authUsecase.ClaimAnonymousResources error posting transaction bundle", err)
	}

	sort.Strings(refs)
	return &contracts.ClaimAnonymousResourcesOutput{
		Count:         len(entries),
		ReferenceList: refs,
	}, nil
}

func (uc *authUsecase) createAnonymousSessionToken(guestID string) (string, error) {
	ttl := time.Duration(constvars.AnonymousSessionTokenTTLDays) * 24 * time.Hour
	now := time.Now().UTC()
	claims := jwt.MapClaims{
		constvars.AnonymousSessionGuestIDClaimKey: guestID,
		"iat": now.Unix(),
		"nbf": now.Unix(),
		"exp": now.Add(ttl).Unix(),
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString([]byte(uc.InternalConfig.JWT.Secret))
}

func (uc *authUsecase) parseAnonymousSessionToken(tokenString string) (string, error) {
	claims := jwt.MapClaims{}
	parsed, err := jwt.ParseWithClaims(tokenString, claims, func(t *jwt.Token) (interface{}, error) {
		if t.Method.Alg() != jwt.SigningMethodHS256.Alg() {
			return nil, fmt.Errorf("unexpected jwt alg: %s", t.Header["alg"])
		}
		return []byte(uc.InternalConfig.JWT.Secret), nil
	})
	if err != nil || parsed == nil || !parsed.Valid {
		return "", fmt.Errorf("invalid anonymous token")
	}

	rawGuestID, ok := claims[constvars.AnonymousSessionGuestIDClaimKey]
	if !ok {
		return "", fmt.Errorf("guest_id missing in token")
	}
	guestID, ok := rawGuestID.(string)
	if !ok || strings.TrimSpace(guestID) == "" {
		return "", fmt.Errorf("guest_id invalid in token")
	}
	return guestID, nil
}

func (uc *authUsecase) resolveOwnerReferenceBySupertokensID(ctx context.Context, supertokensUserID string, roles []string) (string, error) {
	// Determine target type from roles. Default to Patient if ambiguous.
	isPractitioner := false
	for _, r := range roles {
		if r == constvars.KonsulinRolePractitioner || r == constvars.RoleTypePractitioner {
			isPractitioner = true
			break
		}
	}

	if isPractitioner {
		practitioners, err := uc.PractitionerFhirClient.FindPractitionerByIdentifier(ctx, constvars.FhirSupertokenSystemIdentifier, supertokensUserID)
		if err != nil {
			return "", err
		}
		if len(practitioners) < 1 || strings.TrimSpace(practitioners[0].ID) == "" {
			return "", fmt.Errorf("practitioner not found for supertokens user id")
		}
		return fmt.Sprintf("Practitioner/%s", practitioners[0].ID), nil
	}

	identifier := fmt.Sprintf("%s|%s", constvars.FhirSupertokenSystemIdentifier, supertokensUserID)
	patients, err := uc.PatientFhirClient.FindPatientByIdentifier(ctx, identifier)
	if err != nil {
		return "", err
	}
	if len(patients) < 1 || strings.TrimSpace(patients[0].ID) == "" {
		return "", fmt.Errorf("patient not found for supertokens user id")
	}
	return fmt.Sprintf("Patient/%s", patients[0].ID), nil
}

// buildClaimEntries builds FHIR batch entries for claiming questionnaire responses.
func buildClaimEntries(responses []fhir_dto.QuestionnaireResponse, ownerRef, guestID string) (entries []map[string]any, refs []string) {
	entries = make([]map[string]any, 0, len(responses))
	refs = make([]string, 0, len(responses))
	for _, response := range responses {
		if !canClaimQuestionnaireResponse(response, ownerRef) {
			continue
		}

		updated := response
		changed := false

		if updated.Author.Reference != ownerRef {
			updated.Author.Reference = ownerRef
			changed = true
		}
		if updated.Subject.Reference != ownerRef {
			updated.Subject.Reference = ownerRef
			changed = true
		}

		if updated.Identifier != nil && updated.Identifier.System == constvars.AnonymousSessionIdentifierSystem && updated.Identifier.Value == guestID {
			updated.Identifier = nil
			changed = true
		}

		if !changed {
			continue
		}

		entry := map[string]any{
			"resource": updated,
			"request": map[string]any{
				"method": http.MethodPut,
				"url":    fmt.Sprintf("%s/%s", constvars.ResourceQuestionnaireResponse, updated.ID),
			},
		}
		entries = append(entries, entry)
		refs = append(refs, fmt.Sprintf("%s/%s", constvars.ResourceQuestionnaireResponse, updated.ID))
	}
	return entries, refs
}

func canClaimQuestionnaireResponse(response fhir_dto.QuestionnaireResponse, ownerRef string) bool {
	if strings.TrimSpace(response.Subject.Reference) != "" && response.Subject.Reference != ownerRef {
		return false
	}
	if strings.TrimSpace(response.Author.Reference) != "" && response.Author.Reference != ownerRef {
		return false
	}
	return true
}

func (uc *authUsecase) CheckUserExists(ctx context.Context, email string) (*contracts.CheckUserExistsOutput, error) {
	requestID, _ := ctx.Value(constvars.CONTEXT_REQUEST_ID_KEY).(string)
	uc.Log.Info("authUsecase.CheckUserExists called",
		zap.String(constvars.LoggingRequestIDKey, requestID),
		zap.String("email", email),
	)

	user, err := passwordless.GetUserByEmail(uc.InternalConfig.Supertoken.KonsulinTenantID, email, utils.CoreCallContext())
	if err != nil {
		uc.Log.Error("authUsecase.CheckUserExists supertokens error get user by email",
			zap.String(constvars.LoggingRequestIDKey, requestID),
			zap.String("email", email),
			zap.Error(err),
		)
		return nil, err
	}

	exists := user != nil
	output := &contracts.CheckUserExistsOutput{
		SupertokenUser:  user,
		PatientIds:      []string{},
		PractitionerIds: []string{},
	}

	if user != nil {
		patientIDs, practitionerIDs, err := lookupFHIRResourceIDs(ctx, uc, user.ID, requestID)
		if err != nil {
			return nil, err
		}
		output.PatientIds = patientIDs
		output.PractitionerIds = practitionerIDs
	}
	uc.Log.Info("authUsecase.CheckUserExists completed",
		zap.String(constvars.LoggingRequestIDKey, requestID),
		zap.String("email", email),
		zap.Bool("exists", exists),
	)

	return output, nil
}

func (uc *authUsecase) CheckUserExistsByPhone(ctx context.Context, phone string) (*contracts.CheckUserExistsOutput, error) {
	requestID, _ := ctx.Value(constvars.CONTEXT_REQUEST_ID_KEY).(string)
	phoneDigits := utils.NormalizePhoneDigits(phone)

	uc.Log.Info("authUsecase.CheckUserExistsByPhone called",
		zap.String(constvars.LoggingRequestIDKey, requestID),
		zap.String("phone", phoneDigits),
	)

	if err := utils.ValidateInternationalPhoneDigits(phoneDigits); err != nil {
		return nil, err
	}

	user, err := passwordless.GetUserByPhoneNumber(uc.InternalConfig.Supertoken.KonsulinTenantID, phoneDigits, utils.CoreCallContext())
	if err != nil {
		uc.Log.Error("authUsecase.CheckUserExistsByPhone supertokens error get user by phone",
			zap.String(constvars.LoggingRequestIDKey, requestID),
			zap.String("phone", phoneDigits),
			zap.Error(err),
		)
		return nil, err
	}

	exists := user != nil
	output := &contracts.CheckUserExistsOutput{
		SupertokenUser:  user,
		PatientIds:      []string{},
		PractitionerIds: []string{},
	}

	if user != nil {
		patientIDs, practitionerIDs, err := lookupFHIRResourceIDs(ctx, uc, user.ID, requestID)
		if err != nil {
			return nil, err
		}
		output.PatientIds = patientIDs
		output.PractitionerIds = practitionerIDs
	}

	uc.Log.Info("authUsecase.CheckUserExistsByPhone completed",
		zap.String(constvars.LoggingRequestIDKey, requestID),
		zap.String("phone", phoneDigits),
		zap.Bool("exists", exists),
	)

	return output, nil
}
