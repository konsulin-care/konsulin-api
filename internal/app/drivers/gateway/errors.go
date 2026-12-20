package gateway

import (
	"errors"
	"fmt"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"

	"github.com/konsulin-care/gateway-sdk-go/wire"
)

// Client-facing and developer-facing texts for the gateway error mapping.
const (
	// clientMsgGatewayUnavailable answers every gateway-dependent call while
	// APP_GATEWAY_URL is unset (standalone mode, PROPOSAL discrepancy 2).
	clientMsgGatewayUnavailable = "This endpoint requires the federation gateway. Configure APP_GATEWAY_URL and enroll this party to use it."
	// clientMsgGatewayNotEnrolled answers a gateway call whose party has no
	// enrollment yet.
	clientMsgGatewayNotEnrolled = "This endpoint requires the federation gateway. Enroll this party to use it."
	// devGatewayNotConfigured is the dev_message code for a missing gateway.
	devGatewayNotConfigured = "GATEWAY_NOT_CONFIGURED"
	// devGatewayNotEnrolled is the dev_message code for a missing enrollment.
	devGatewayNotEnrolled = "GATEWAY_NOT_ENROLLED"
	// devGatewayTransport prefixes dev_message for transport failures.
	devGatewayTransport = "GATEWAY_TRANSPORT_ERROR"
	// devGatewayError stands in for a wire error without a catalog code.
	devGatewayError = "GATEWAY_ERROR"
	// devGatewayProviderStatus prefixes dev_message for a non-2xx provider
	// status returned on a sync reply.
	devGatewayProviderStatus = "PROVIDER_STATUS_ERROR"
)

// MapError converts an adapter error into an exceptions.CustomError the
// HTTP layer can render:
//   - contracts.ErrGatewayNotConfigured answers 503 with the
//     configure-the-gateway client message and dev_message
//     GATEWAY_NOT_CONFIGURED;
//   - contracts.ErrGatewayNotEnrolled answers 503 with dev_message
//     GATEWAY_NOT_ENROLLED;
//   - contracts.ErrListingModeMismatch and
//     contracts.ErrIdempotencyInProgress answer 409, and
//     contracts.ErrIdempotencyKeyReused answers 422, keeping the gateway
//     GW-* code in dev_message when the error wraps a *wire.Error;
//   - contracts.ErrUnexpectedInvokeMode answers 502;
//   - a *contracts.ProviderStatusError answers 429 when its Status is 429
//     and 502 otherwise;
//   - a *wire.Error keeps the gateway's HTTP status (except a GW-HOOK-009
//     memory-cap answer, which always answers 503), with the GW-* code
//     and the gateway request_id in dev_message;
//   - any other (transport) error answers 502 with the cause in
//     dev_message.
//
// Parameters: err is the error surfaced by Client.Do or Invoke (may be nil).
// Returns: the mapped *exceptions.CustomError, or nil for a nil error.
// Never panics.
func MapError(err error) *exceptions.CustomError {
	if err == nil {
		return nil
	}
	if errors.Is(err, contracts.ErrGatewayNotConfigured) {
		return exceptions.BuildNewCustomError(nil, constvars.StatusServiceUnavailable,
			clientMsgGatewayUnavailable, devGatewayNotConfigured)
	}
	if errors.Is(err, contracts.ErrGatewayNotEnrolled) {
		return exceptions.BuildNewCustomError(nil, constvars.StatusServiceUnavailable,
			clientMsgGatewayNotEnrolled, devGatewayNotEnrolled)
	}
	if errors.Is(err, contracts.ErrListingModeMismatch) {
		return mapInvokeSentinel(err, constvars.StatusConflict, "GW-HOOK-010")
	}
	if errors.Is(err, contracts.ErrIdempotencyInProgress) {
		return mapInvokeSentinel(err, constvars.StatusConflict, "GW-API-002")
	}
	if errors.Is(err, contracts.ErrIdempotencyKeyReused) {
		return mapInvokeSentinel(err, constvars.StatusUnprocessableEntity, "GW-HOOK-008")
	}
	if errors.Is(err, contracts.ErrUnexpectedInvokeMode) {
		return exceptions.BuildNewCustomError(nil, constvars.StatusBadGateway,
			constvars.ErrClientCannotProcessRequest, err.Error())
	}
	var providerErr *contracts.ProviderStatusError
	if errors.As(err, &providerErr) && providerErr != nil {
		status := constvars.StatusBadGateway
		if providerErr.Status == constvars.StatusTooManyRequests {
			status = constvars.StatusTooManyRequests
		}
		return exceptions.BuildNewCustomError(nil, status,
			constvars.ErrClientCannotProcessRequest,
			fmt.Sprintf("%s: %v", devGatewayProviderStatus, providerErr))
	}
	var wireErr *wire.Error
	if errors.As(err, &wireErr) && wireErr != nil {
		return mapWireError(wireErr)
	}
	return exceptions.BuildNewCustomError(nil, constvars.StatusBadGateway,
		constvars.ErrClientCannotProcessRequest,
		fmt.Sprintf("%s: %v", devGatewayTransport, err))
}

// mapInvokeSentinel renders an invoke sentinel as a CustomError with the
// given status, reusing the wrapped *wire.Error's client message and GW-*
// code when present and falling back to fallbackCode otherwise.
// Parameters: err is the sentinel-carrying error, status the HTTP status to
// answer, fallbackCode the GW-* code used when no wire error is wrapped.
// Returns: the mapped *exceptions.CustomError. Never panics.
func mapInvokeSentinel(err error, status int, fallbackCode string) *exceptions.CustomError {
	var wireErr *wire.Error
	if errors.As(err, &wireErr) && wireErr != nil {
		ce := mapWireError(wireErr)
		ce.StatusCode = status
		return ce
	}
	return exceptions.BuildNewCustomError(nil, status,
		constvars.ErrClientCannotProcessRequest, fmt.Sprintf("%s: %v", fallbackCode, err))
}

// mapWireError maps an SDK *wire.Error to a CustomError keeping the
// gateway's HTTP status (falling back to 502 when the status is unset,
// except GW-HOOK-009 which always answers 503) and putting the GW-* code
// plus the gateway request_id in dev_message.
// Parameters: wireErr is the decoded gateway error envelope.
// Returns: the mapped *exceptions.CustomError. Never panics.
func mapWireError(wireErr *wire.Error) *exceptions.CustomError {
	status := wireErr.Status
	if wireErr.Code == "GW-HOOK-009" {
		status = constvars.StatusServiceUnavailable
	} else if status <= 0 {
		status = constvars.StatusBadGateway
	}
	clientMsg := wireErr.Message
	if clientMsg == "" {
		clientMsg = constvars.ErrClientCannotProcessRequest
	}
	devMsg := wireErr.Code
	if devMsg == "" {
		devMsg = devGatewayError
	}
	if wireErr.RequestID != "" {
		devMsg = fmt.Sprintf("%s request_id=%s", devMsg, wireErr.RequestID)
	}
	return exceptions.BuildNewCustomError(nil, status, clientMsg, devMsg)
}
