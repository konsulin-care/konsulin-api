package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"

	"go.uber.org/zap"
)

// notifyProviderAsyncInput carries the patient and payment fields the
// practitioner payment notification repeats in its payload.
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

// notifyProviderPayload builds the notification payload map from the input:
// the patient display name, an RFC3339 payment timestamp, the slot bounds, the
// invoiced and paid amounts, and the contact map extracted from the patient
// telecom entries (phone and email systems only).
// Parameters: input carries the patient and payment fields.
// Returns: the payload map ready to marshal. Never panics.
func notifyProviderPayload(input notifyProviderAsyncInput) map[string]any {
	contact := make(map[string]string)
	for _, telecom := range input.patient.Telecom {
		switch telecom.System {
		case fhir_dto.ContactPointSystemPhone:
			contact["phone"] = telecom.Value
		case fhir_dto.ContactPointSystemEmail:
			contact["email"] = telecom.Value
		}
	}
	return map[string]any{
		"patientName":   input.patient.FullName(),
		"paymentDate":   time.Now().Format(time.RFC3339),
		"timeSlotStart": input.timeSlotStart,
		"timeSlotEnd":   input.timeSlotEnd,
		"amount":        input.amount,
		"amountPaid":    input.amountPaid,
		"contact":       contact,
	}
}

// resolveAutomationParty picks the automation party id from the trimmed
// gateway id when non-empty, else from the trimmed internal config id.
// Parameters: gatewayID the gateway dep id, configID the config fallback id.
// Returns: the resolved party id, or "" when both ids are blank. Never panics.
func resolveAutomationParty(gatewayID, configID string) string {
	if trimmed := strings.TrimSpace(gatewayID); trimmed != "" {
		return trimmed
	}
	return strings.TrimSpace(configID)
}

// notifyProviderInvokeError classifies a mode-aware invoke result: an async
// outcome or a 2xx sync outcome counts as delivered; a nil result, a non-2xx
// sync provider status or an unknown mode reports the matching error.
// Parameters: result the invoke result to classify.
// Returns: nil when delivered, otherwise the error naming the failure. Never
// panics.
func notifyProviderInvokeError(result *contracts.InvokeResult) error {
	if result == nil {
		return errors.New("gateway: invoke returned nil result")
	}
	switch result.Mode {
	case "async":
		// Accepted by the gateway outbox; delivery is asynchronous.
		return nil
	case "sync":
		if result.Status >= 200 && result.Status <= 299 {
			// Relayed a 2xx provider reply synchronously.
			return nil
		}
		return &contracts.ProviderStatusError{Status: result.Status}
	default:
		return fmt.Errorf("gateway: invoke %s mode %q: %w",
			notifyProviderListingName, result.Mode, contracts.ErrUnexpectedInvokeMode)
	}
}

// notifyProviderAsync invokes the practitioner payment notification through
// the usecase's gateway WebhookInvoker onto the automation party's
// notify-provider listing (best effort): the payload carries the existing
// practitioner/payment fields and user_ref stays empty because the listing is
// party-scoped. It never POSTs to /hook/notify-provider anymore. When the
// gateway is disabled or APP_AUTOMATION_PARTY_ID is empty the notification is
// skipped with a log and no error surfaces to the caller. An async outcome or
// a 2xx sync outcome counts as delivered; an invoke error or a non-2xx sync
// outcome is logged without failing the payment flow. The payload build,
// party resolution and result classification live in the helpers above so the
// method stays under the gocognit complexity threshold.
func (uc *paymentUsecase) notifyProviderAsync(
	ctx context.Context,
	input notifyProviderAsyncInput,
) {
	if uc.InternalConfig == nil || !uc.InternalConfig.Gateway.Enabled || uc.Gateway.Webhooks == nil {
		uc.Log.Info("notifyProviderAsync skipped: gateway disabled")
		return
	}
	automationParty := resolveAutomationParty(uc.Gateway.AutomationPartyID, uc.InternalConfig.Gateway.AutomationPartyID)
	if automationParty == "" {
		uc.Log.Info("notifyProviderAsync skipped: APP_AUTOMATION_PARTY_ID is empty")
		return
	}

	payloadBytes, err := json.Marshal(notifyProviderPayload(input))
	if err != nil {
		uc.Log.Error("notifyProviderAsync failed to marshal payload",
			zap.Error(err),
		)
		return
	}

	result, err := uc.Gateway.Webhooks.Invoke(ctx, automationParty, notifyProviderListingName, "", payloadBytes)
	if err == nil {
		err = notifyProviderInvokeError(result)
	}
	if err != nil {
		uc.Log.Error("notifyProviderAsync enqueue failed",
			zap.String("service", notifyProviderListingName),
			zap.String("automationParty", automationParty),
			zap.Error(err),
		)
		return
	}

	uc.Log.Info("notifyProviderAsync notification enqueued",
		zap.String("service", notifyProviderListingName),
		zap.String("automationParty", automationParty),
	)
}
