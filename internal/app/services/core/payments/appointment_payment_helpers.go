package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/slot"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/dto/requests"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

// buildAppointmentPaymentBundle constructs all bundle entries for the appointment payment
func (uc *paymentUsecase) buildAppointmentPaymentBundle(
	ctx context.Context,
	req *requests.AppointmentPaymentRequest,
	precond *preconditionData,
	allPractitionerRoles []fhir_dto.PractitionerRole,
	appointment *fhir_dto.Appointment,
) ([]map[string]any, string, string, error) {
	requestID, _ := ctx.Value(constvars.CONTEXT_REQUEST_ID_KEY).(string)

	var entries []map[string]any

	paymentReconID := uuid.New().String()
	paymentNoticeID := uuid.New().String()
	conditionID := uuid.New().String()
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)

	paymentRecon := fhir_dto.PaymentReconciliation{
		ResourceType: constvars.ResourcePaymentReconciliation,
		Meta: fhir_dto.Meta{
			LastUpdated: now,
		},
		ID:            paymentReconID,
		Status:        fhir_dto.PaymentReconciliationStatusActive,
		Created:       nowStr,
		Outcome:       fhir_dto.PaymentReconciliationOutcomeComplete,
		PaymentDate:   now.Format(time.DateOnly),
		PaymentAmount: *precond.Invoice.TotalNet,
		Requestor: &fhir_dto.Reference{
			Reference: req.PractitionerRoleID,
		},
		PaymentIssuer: &fhir_dto.Reference{
			Reference: constvars.ResourceOrganization + "/" + constvars.KonsulinOrganizationResourceID,
		},
	}
	entries = append(entries, map[string]any{
		constvars.FhirFieldRequest: map[string]any{
			constvars.FhirFieldMethod: constvars.MethodPut,
			constvars.FhirFieldURL:    constvars.ResourcePaymentReconciliation + "/" + paymentReconID,
		},
		constvars.FhirFieldResource: paymentRecon,
	})

	paymentNotice := fhir_dto.PaymentNotice{
		ResourceType: constvars.ResourcePaymentNotice,
		ID:           paymentNoticeID,
		Meta: fhir_dto.Meta{
			LastUpdated: now,
		},
		Status:  fhir_dto.PaymentNoticeStatusActive,
		Created: nowStr,
		Request: &fhir_dto.Reference{
			Reference: req.InvoiceID,
		},
		Provider: &fhir_dto.Reference{
			Reference: req.PractitionerRoleID,
		},
		Payment: &fhir_dto.Reference{
			Reference: constvars.ResourcePaymentReconciliation + "/" + paymentReconID,
		},
		Recipient: &fhir_dto.Reference{
			Reference: constvars.ResourceOrganization + "/" + constvars.KonsulinOrganizationResourceID,
		},
		Amount: *precond.Invoice.TotalNet,
	}
	entries = append(entries, map[string]any{
		constvars.FhirFieldRequest: map[string]any{
			constvars.FhirFieldMethod: constvars.FhirBundleMethodPut,
			constvars.FhirFieldURL:    constvars.ResourcePaymentNotice + "/" + paymentNoticeID,
		},
		constvars.FhirFieldResource: paymentNotice,
	})

	if strings.TrimSpace(req.Condition) != "" {
		condition := fhir_dto.Condition{
			ResourceType: constvars.ResourceCondition,
			ID:           conditionID,
			Meta: fhir_dto.Meta{
				LastUpdated: now,
			},
			Subject: fhir_dto.Reference{
				Reference: req.PatientID,
			},
			Asserter: &fhir_dto.Reference{
				Reference: req.PatientID,
			},
			Evidence: []fhir_dto.ConditionEvidence{
				{
					Code: []fhir_dto.CodeableConcept{
						{
							Text: req.Condition,
						},
					},
				},
			},
		}
		entries = append(entries, map[string]any{
			constvars.FhirFieldRequest: map[string]any{
				constvars.FhirFieldMethod: constvars.FhirBundleMethodPut,
				constvars.FhirFieldURL:    constvars.ResourceCondition + "/" + conditionID,
			},
			constvars.FhirFieldResource: condition,
		})
	}

	// The appointment already exists (created by the BFF as proposed); the caller
	// has set its status to booked. Emit a PUT so the status transition is atomic
	// with the payment records and slot adjustments in this transaction bundle.
	entries = append(entries, map[string]any{
		constvars.FhirFieldRequest: map[string]any{
			constvars.FhirFieldMethod: constvars.FhirBundleMethodPut,
			constvars.FhirFieldURL:    constvars.ResourceAppointment + "/" + appointment.ID,
		},
		constvars.FhirFieldResource: appointment,
	})

	slotEntries, err := uc.buildSlotAdjustmentEntries(ctx, precond, allPractitionerRoles)
	if err != nil {
		uc.Log.Error("buildAppointmentPaymentBundle failed to build slot adjustments",
			zap.String(constvars.LoggingRequestIDKey, requestID),
			zap.Error(err),
		)
		return nil, "", "", err
	}
	entries = append(entries, slotEntries...)

	return entries, appointment.ID, paymentNoticeID, nil
}

// DayAdjustmentConfig groups the intra-day parameters for slot adjustment computation.
type DayAdjustmentConfig struct {
	Day    time.Time
	DayEnd time.Time
}

// buildDayAdjustmentEntries computes slot adjustments for a single day within an appointment window.
func (uc *paymentUsecase) buildDayAdjustmentEntries(
	ctx context.Context,
	requestID string,
	precond *preconditionData,
	role fhir_dto.PractitionerRole,
	schedule fhir_dto.Schedule,
	config DayAdjustmentConfig,
) ([]map[string]any, error) {
	var entries []map[string]any

	// Clip appointment window to the day segment
	segmentStart := precond.Slot.Start
	if segmentStart.Before(config.Day) {
		segmentStart = config.Day
	}
	segmentEnd := precond.Slot.End
	if segmentEnd.After(config.DayEnd) {
		segmentEnd = config.DayEnd
	}
	if !segmentEnd.After(segmentStart) {
		return entries, nil
	}

	params := contracts.SlotSearchParams{
		Start:  "lt" + config.DayEnd.Format(time.RFC3339),
		End:    "gt" + config.Day.Format(time.RFC3339),
		Status: "",
	}

	existingSlots, err := uc.SlotFhirClient.FindSlotsByScheduleWithQuery(ctx, schedule.ID, params)
	if err != nil {
		uc.Log.Warn("buildDayAdjustmentEntries failed to fetch existing slots",
			zap.String(constvars.LoggingRequestIDKey, requestID),
			zap.String("roleId", role.ID),
			zap.Error(err),
		)
		return nil, nil
	}

	toCreate, adjErr := slot.BuildSlotAdjustmentForAppointment(
		role,
		schedule,
		existingSlots,
		segmentStart,
		segmentEnd,
		precond.Slot.ID,
	)
	if adjErr != nil {
		uc.Log.Warn("buildDayAdjustmentEntries failed to compute adjustments",
			zap.String(constvars.LoggingRequestIDKey, requestID),
			zap.String("roleId", role.ID),
			zap.Error(adjErr),
		)
		return nil, nil
	}

	for _, newSlot := range toCreate {
		entries = append(entries, map[string]any{
			constvars.FhirFieldRequest: map[string]any{
				constvars.FhirFieldMethod: "POST",
				constvars.FhirFieldURL:    constvars.ResourceSlot,
			},
			constvars.FhirFieldResource: map[string]any{
				constvars.FhirFieldResourceType: constvars.ResourceSlot,
				"schedule": map[string]any{
					"reference": "Schedule/" + schedule.ID,
				},
				"status": string(newSlot.Status),
				"start":  newSlot.Start.Format(time.RFC3339),
				"end":    newSlot.End.Format(time.RFC3339),
				"meta": map[string]any{
					"tag": []map[string]any{{"code": slot.SlotTagSystemGenerated}},
				},
			},
		})
	}

	return entries, nil
}

// buildSlotAdjustmentEntries generates bundle entries for slot adjustments across all practitioner roles
func (uc *paymentUsecase) buildSlotAdjustmentEntries(
	ctx context.Context,
	precond *preconditionData,
	allPractitionerRoles []fhir_dto.PractitionerRole,
) ([]map[string]any, error) {
	requestID, _ := ctx.Value(constvars.CONTEXT_REQUEST_ID_KEY).(string)

	var entries []map[string]any

	for _, role := range allPractitionerRoles {
		schedules, err := uc.ScheduleFhirClient.FindScheduleByPractitionerRoleID(ctx, role.ID)
		if err != nil || len(schedules) == 0 {
			uc.Log.Warn("buildSlotAdjustmentEntries failed to find schedule for role",
				zap.String(constvars.LoggingRequestIDKey, requestID),
				zap.String("roleId", role.ID),
				zap.Error(err),
			)
			continue
		}

		schedule := schedules[0]

		loc, tzErr := role.GetPreferredTimezone()
		if tzErr != nil {
			uc.Log.Warn("buildSlotAdjustmentEntries failed to get timezone",
				zap.String(constvars.LoggingRequestIDKey, requestID),
				zap.String("roleId", role.ID),
				zap.Error(tzErr),
			)
			continue
		}

		slotStartLocal := precond.Slot.Start.In(loc)
		slotEndLocal := precond.Slot.End.In(loc)
		for day := time.Date(slotStartLocal.Year(), slotStartLocal.Month(), slotStartLocal.Day(), 0, 0, 0, 0, loc); !day.After(time.Date(slotEndLocal.Year(), slotEndLocal.Month(), slotEndLocal.Day(), 0, 0, 0, 0, loc)); day = day.Add(24 * time.Hour) {
			dayEnd := day.Add(24 * time.Hour)
			dayEntries, dayErr := uc.buildDayAdjustmentEntries(ctx, requestID, precond, role, schedule, DayAdjustmentConfig{
				Day: day, DayEnd: dayEnd,
			})
			if dayErr != nil {
				return nil, dayErr
			}
			entries = append(entries, dayEntries...)
		}
	}

	return entries, nil
}

type notifyProviderAsyncInput struct {
	patient       *fhir_dto.Patient
	paymentDate   string
	timeSlotStart string
	timeSlotEnd   string
	amount        string
	amountPaid    string
}

// notifyProviderListingName is the gateway listing the practitioner
// notification is enqueued on; it is served by the automation party.
const notifyProviderListingName = "notify-provider"

// notifyProviderAsync invokes the practitioner payment notification through
// the usecase's gateway WebhookInvoker onto the automation party's
// notify-provider listing (best effort): the payload carries the existing
// practitioner/payment fields and user_ref stays empty because the listing is
// party-scoped. It never POSTs to /hook/notify-provider anymore. When the
// gateway is disabled or APP_AUTOMATION_PARTY_ID is empty the notification is
// skipped with a log and no error surfaces to the caller. An async outcome or
// a 2xx sync outcome counts as delivered; an invoke error or a non-2xx sync
// outcome is logged without failing the payment flow.
func (uc *paymentUsecase) notifyProviderAsync(
	ctx context.Context,
	input notifyProviderAsyncInput,
) {
	if uc.InternalConfig == nil || !uc.InternalConfig.Gateway.Enabled || uc.Gateway.Webhooks == nil {
		uc.Log.Info("notifyProviderAsync skipped: gateway disabled")
		return
	}
	automationParty := strings.TrimSpace(uc.Gateway.AutomationPartyID)
	if automationParty == "" {
		automationParty = strings.TrimSpace(uc.InternalConfig.Gateway.AutomationPartyID)
	}
	if automationParty == "" {
		uc.Log.Info("notifyProviderAsync skipped: APP_AUTOMATION_PARTY_ID is empty")
		return
	}

	payload := map[string]any{
		"patientName":   input.patient.FullName(),
		"paymentDate":   time.Now().Format(time.RFC3339),
		"timeSlotStart": input.timeSlotStart,
		"timeSlotEnd":   input.timeSlotEnd,
		"amount":        input.amount,
		"amountPaid":    input.amountPaid,
	}

	contact := make(map[string]string)
	if len(input.patient.Telecom) > 0 {
		for _, telecom := range input.patient.Telecom {
			switch telecom.System {
			case "phone":
				contact["phone"] = telecom.Value
			case "email":
				contact["email"] = telecom.Value
			}
		}
	}
	payload["contact"] = contact

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		uc.Log.Error("notifyProviderAsync failed to marshal payload",
			zap.Error(err),
		)
		return
	}

	result, err := uc.Gateway.Webhooks.Invoke(ctx, automationParty, notifyProviderListingName, "", payloadBytes)
	if err != nil {
		uc.Log.Error("notifyProviderAsync enqueue failed",
			zap.String("service", notifyProviderListingName),
			zap.String("automationParty", automationParty),
			zap.Error(err),
		)
		return
	}
	if result == nil {
		uc.Log.Error("notifyProviderAsync enqueue failed",
			zap.String("service", notifyProviderListingName),
			zap.String("automationParty", automationParty),
			zap.Error(errors.New("nil invoke result")),
		)
		return
	}
	switch result.Mode {
	case "async":
		// Accepted by the gateway outbox; delivery is asynchronous.
	case "sync":
		if result.Status < 200 || result.Status > 299 {
			uc.Log.Error("notifyProviderAsync enqueue failed",
				zap.String("service", notifyProviderListingName),
				zap.String("automationParty", automationParty),
				zap.Int("status", result.Status),
				zap.Error(&contracts.ProviderStatusError{Status: result.Status}),
			)
			return
		}
	default:
		uc.Log.Error("notifyProviderAsync enqueue failed",
			zap.String("service", notifyProviderListingName),
			zap.String("automationParty", automationParty),
			zap.String("mode", result.Mode),
			zap.Error(contracts.ErrUnexpectedInvokeMode),
		)
		return
	}

	uc.Log.Info("notifyProviderAsync notification enqueued",
		zap.String("service", notifyProviderListingName),
		zap.String("automationParty", automationParty),
	)
}

// acquireBookingLocks acquires the practitioner-day locks for a booking. The
// practitionerID comes from the booked role only; sibling roles are never resolved,
// so schedule-less or period-less sibling roles cannot break the booking.
func (uc *paymentUsecase) acquireBookingLocks(ctx context.Context, precond *preconditionData, ttl time.Duration) (func(context.Context), error) {
	practitionerID := strings.TrimPrefix(precond.PractitionerRole.Practitioner.Reference, constvars.FHIRRefPrefixPractitioner)
	return uc.SlotUsecase.AcquireLocksForPractitionerDay(ctx, practitionerID, precond.Slot.Start, precond.Slot.End, ttl)
}

// errCrossRoleOverlapFound signals that a sibling check found a conflicting slot;
// it cancels any remaining sibling checks through the errgroup context.
var errCrossRoleOverlapFound = errors.New("cross-role overlap found")

// findCrossRoleOverlap returns the first non-free slot in any schedulable sibling
// schedule overlapping [start,end), excluding the booked schedule (checked by the
// caller). Roles without schedules are skipped. Returns (nil, nil) when clear.
// Per-role checks run concurrently with bounded parallelism so the booking lock
// is held only briefly; the first detected overlap cancels the remaining checks.
func (uc *paymentUsecase) findCrossRoleOverlap(
	ctx context.Context,
	roles []fhir_dto.PractitionerRole,
	bookedScheduleID string,
	start, end time.Time,
) (*fhir_dto.Slot, error) {
	overlapParams := contracts.SlotSearchParams{
		Start:  "lt" + end.Format(time.RFC3339),
		End:    "gt" + start.Format(time.RFC3339),
		Status: fhir_dto.SlotStatus(string(fhir_dto.SlotStatusBusy) + "," + string(fhir_dto.SlotStatusBusyUnavailable) + "," + string(fhir_dto.SlotStatusBusyTentative)),
	}

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(4) // bound concurrent sibling checks

	var (
		mu      sync.Mutex
		overlap *fhir_dto.Slot
	)
	for _, role := range roles {
		r := role
		g.Go(func() error {
			hit, err := uc.checkRoleOverlap(gctx, r, bookedScheduleID, start, end, overlapParams)
			if err != nil {
				return err
			}
			if hit == nil {
				return nil
			}
			mu.Lock()
			if overlap == nil {
				overlap = hit
			}
			mu.Unlock()
			return errCrossRoleOverlapFound
		})
	}

	if err := g.Wait(); err != nil && overlap == nil {
		return nil, err
	}
	return overlap, nil
}

// checkRoleOverlap returns the first non-free slot in any schedulable schedule
// of role overlapping [start,end), skipping the booked schedule. Returns
// (nil, nil) when clear. Runs as the per-role unit of the concurrent
// cross-role overlap check.
func (uc *paymentUsecase) checkRoleOverlap(
	ctx context.Context,
	role fhir_dto.PractitionerRole,
	bookedScheduleID string,
	start, end time.Time,
	params contracts.SlotSearchParams,
) (*fhir_dto.Slot, error) {
	scheds, err := uc.ScheduleFhirClient.FindScheduleByPractitionerRoleID(ctx, role.ID)
	if err != nil {
		return nil, err
	}
	for _, sched := range scheds {
		if sched.ID == bookedScheduleID {
			continue
		}
		slots, err := uc.SlotFhirClient.FindSlotsByScheduleWithQuery(ctx, sched.ID, params)
		if err != nil {
			return nil, err
		}
		if found := getOverlappingNonFreeSlots(slots, start, end); len(found) > 0 {
			return &found[0], nil
		}
	}
	return nil, nil
}

// acquireNotificationLocks acquires the practitioner-day locks for a payment
// callback, resolving the practitionerID from the callback's practitioner role.
// The slot window determines the affected local days.
func (uc *paymentUsecase) acquireNotificationLocks(ctx context.Context, fields appointmentExternalIDFields, slot *fhir_dto.Slot, ttl time.Duration) (func(context.Context), error) {
	role, err := uc.PractitionerRoleFhirClient.FindPractitionerRoleByID(ctx, fields.PractitionerRoleID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch practitioner role %s: %w", fields.PractitionerRoleID, err)
	}
	if role == nil {
		return nil, fmt.Errorf("practitioner role %s not found", fields.PractitionerRoleID)
	}
	practitionerID := strings.TrimPrefix(role.Practitioner.Reference, constvars.FHIRRefPrefixPractitioner)
	return uc.SlotUsecase.AcquireLocksForPractitionerDay(ctx, practitionerID, slot.Start, slot.End, ttl)
}

// getOverlappingNonFreeSlots filters FHIR Slot query results for slots whose time range
// overlaps with [slotStart, slotEnd). Only non-free slots (busy, busy-unavailable,
// busy-tentative) are considered as conflicts. Free slots are ignored since they are dynamically generated.
func getOverlappingNonFreeSlots(slots []fhir_dto.Slot, slotStart, slotEnd time.Time) []fhir_dto.Slot {
	var overlapping []fhir_dto.Slot
	for _, s := range slots {
		if s.Status != fhir_dto.SlotStatusBusy && s.Status != fhir_dto.SlotStatusBusyUnavailable && s.Status != fhir_dto.SlotStatusBusyTentative {
			continue
		}
		// Overlap condition: existing slot starts before requested ends AND existing slot ends after requested starts
		if s.Start.Before(slotEnd) && s.End.After(slotStart) {
			overlapping = append(overlapping, s)
		}
	}
	return overlapping
}

// fetchPreconditionData fetches all resources needed for appointment payment bundle building.
// Unlike ensurePreconditionsValid, it does NOT validate slot status (needed for callback where slot is busy-tentative).
func (uc *paymentUsecase) fetchPreconditionData(
	ctx context.Context,
	req *requests.AppointmentPaymentRequest,
) (*preconditionData, error) {
	requestID, _ := ctx.Value(constvars.CONTEXT_REQUEST_ID_KEY).(string)

	// Fetch patient separately since no identity validation is needed
	patientID := strings.TrimPrefix(req.PatientID, constvars.FHIRRefPrefixPatient)
	fetchedPatient, pErr := uc.PatientFhirClient.FindPatientByID(ctx, patientID)
	if pErr != nil {
		uc.Log.Error("fetchPreconditionData failed to fetch patient",
			zap.String(constvars.LoggingRequestIDKey, requestID),
			zap.Error(pErr),
		)
		return nil, exceptions.BuildNewCustomError(
			pErr,
			constvars.StatusBadRequest,
			"Failed to fetch patient data. Please try again.",
			"precondition fetch failed",
		)
	}

	res, err := uc.fetchCommonResources(ctx, req)
	if err != nil {
		return nil, err
	}

	var schedule *fhir_dto.Schedule
	if res.schedulesErr == nil && len(res.schedules) > 0 {
		schedule = &res.schedules[0]
	}

	return &preconditionData{
		Slot:              res.slot,
		PractitionerRole:  res.practitionerRole,
		HealthcareService: res.healthcareService,
		Practitioner:      res.practitioner,
		Patient:           fetchedPatient,
		Invoice:           &res.invoices[0],
		Schedule:          schedule,
	}, nil
}

// formatMoney formats Money to display string
func formatMoney(money *fhir_dto.Money) string {
	if money == nil {
		return "IDR 0"
	}
	return fmt.Sprintf("%s %.0f", money.Currency, money.Value)
}

// constUnknownResourceType is the fallback resource type label when a concurrent
// fetch fails without carrying a typed resourceFetchError.
const constUnknownResourceType = "unknown"

// fetchedResources holds all resources fetched by fetchCommonResources.
type fetchedResources struct {
	slot              *fhir_dto.Slot
	practitionerRole  *fhir_dto.PractitionerRole
	healthcareService *fhir_dto.HealthcareService
	practitioner      *fhir_dto.Practitioner
	invoices          []fhir_dto.Invoice
	schedules         []fhir_dto.Schedule
	schedulesErr      error
}

// resolveHealthcareServiceID derives the healthcare service ID from the request
// or falls back to the practitioner role's referenced service.
func resolveHealthcareServiceID(req *requests.AppointmentPaymentRequest, role *fhir_dto.PractitionerRole) string {
	hsID := strings.TrimPrefix(req.HealthcareServiceID, constvars.FHIRRefPrefixHealthcareService)
	if hsID == "" && role != nil && len(role.HealthcareService) > 0 {
		hsID = strings.TrimPrefix(role.HealthcareService[0].Reference, constvars.FHIRRefPrefixHealthcareService)
	}
	return hsID
}

// fetchPractitioner fetches a Practitioner by its FHIR reference (e.g. "Practitioner/abc-123").
func (uc *paymentUsecase) fetchPractitioner(ctx context.Context, practitionerRef string) (*fhir_dto.Practitioner, error) {
	practitionerID := strings.TrimPrefix(practitionerRef, constvars.FHIRRefPrefixPractitioner)
	practitioner, err := uc.PractitionerFhirClient.FindPractitionerByID(ctx, practitionerID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch practitioner: %w", err)
	}
	return practitioner, nil
}

// fetchCommonResources fetches all resources shared by fetchPreconditionData and
// ensurePreconditionsValid: slot, practitioner role, invoice, schedule, healthcare
// service, and practitioner. Patient fetch is handled by the caller.
func (uc *paymentUsecase) fetchCommonResources(
	ctx context.Context,
	req *requests.AppointmentPaymentRequest,
) (*fetchedResources, error) {
	requestID, _ := ctx.Value(constvars.CONTEXT_REQUEST_ID_KEY).(string)

	slotID := strings.TrimPrefix(req.SlotID, "Slot/")
	practitionerRoleID := strings.TrimPrefix(req.PractitionerRoleID, constvars.FHIRRefPrefixPractitionerRole)
	invoiceID := strings.TrimPrefix(req.InvoiceID, constvars.FHIRRefPrefixInvoice)

	g, gctx := errgroup.WithContext(ctx)
	var res fetchedResources

	g.Go(func() error {
		s, err := uc.SlotFhirClient.FindSlotByID(gctx, slotID)
		if err != nil {
			return &resourceFetchError{resource: "slot", err: err}
		}
		res.slot = s
		return nil
	})

	g.Go(func() error {
		pr, err := uc.PractitionerRoleFhirClient.FindPractitionerRoleByID(gctx, practitionerRoleID)
		if err != nil {
			return &resourceFetchError{resource: "practitionerRole", err: err}
		}
		res.practitionerRole = pr
		return nil
	})

	g.Go(func() error {
		inv, err := uc.InvoiceFhirClient.Search(gctx, contracts.InvoiceSearchParams{ID: invoiceID})
		if err != nil {
			return &resourceFetchError{resource: "invoice", err: err}
		}
		res.invoices = inv
		return nil
	})

	g.Go(func() error {
		sched, err := uc.ScheduleFhirClient.FindScheduleByPractitionerRoleID(gctx, practitionerRoleID)
		if err != nil {
			res.schedulesErr = err
			return nil //nolint:nilerr // intentionally storing error in schedulesErr for caller to handle
		}
		res.schedules = sched
		return nil
	})

	if err := g.Wait(); err != nil {
		resType := constUnknownResourceType
		if fe, ok := err.(*resourceFetchError); ok {
			resType = fe.resource
		}
		uc.Log.Error("fetchCommonResources failed to fetch resource",
			zap.String(constvars.LoggingRequestIDKey, requestID),
			zap.String("resourceType", resType),
			zap.Error(err),
		)
		return nil, exceptions.BuildNewCustomError(
			fmt.Errorf("failed to fetch %s", resType),
			constvars.StatusBadRequest,
			"Failed to fetch required data. Please try again.",
			"precondition fetch failed",
		)
	}

	if len(res.invoices) != 1 {
		return nil, exceptions.BuildNewCustomError(
			nil,
			constvars.StatusNotFound,
			"Invoice not found or multiple invoices found",
			fmt.Sprintf("invoice %s not found or multiple invoices found", invoiceID),
		)
	}

	// Fetch HealthcareService — derive from PractitionerRole if not explicitly provided
	hsID := resolveHealthcareServiceID(req, res.practitionerRole)
	if hsID == "" {
		practitionerRoleID := strings.TrimPrefix(req.PractitionerRoleID, constvars.FHIRRefPrefixPractitionerRole)
		return nil, exceptions.BuildNewCustomError(
			fmt.Errorf("healthcare service could not be resolved: not provided in request and no HealthcareService reference found in PractitionerRole %s", practitionerRoleID),
			constvars.StatusBadRequest,
			"Healthcare service is required for this appointment. Please provide a valid healthcareServiceId.",
			"healthcareServiceID resolution failed",
		)
	}
	hs, hsErr := uc.fetchHealthcareService(ctx, hsID)
	if hsErr != nil {
		return nil, exceptions.BuildNewCustomError(
			hsErr,
			constvars.StatusInternalServerError,
			"Failed to fetch healthcare service",
			hsErr.Error(),
		)
	}
	res.healthcareService = hs

	// Fetch Practitioner
	practitioner, practErr := uc.fetchPractitioner(ctx, res.practitionerRole.Practitioner.Reference)
	if practErr != nil {
		return nil, exceptions.BuildNewCustomError(
			practErr,
			constvars.StatusInternalServerError,
			"failed to fetch practitioner",
			"failed to fetch practitioner",
		)
	}
	res.practitioner = practitioner

	return &res, nil
}
