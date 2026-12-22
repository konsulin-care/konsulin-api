package middlewares

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEnforceRBACDenialIsTyped covers the first assertion: a policy denial
// returns a typed rbacDeniedError instead of the legacy bare error.
func TestEnforceRBACDenialIsTyped(t *testing.T) {
	enf := testEnforcer(t)
	req := rbacRequest{
		method:         http.MethodPost,
		normalizedPath: "/fhir/Organization",
		url:            "/fhir/Organization",
		fhirID:         "prac-1",
		resource:       []byte(`{"resourceType":"Organization","name":"Example"}`),
	}

	err := enforceRBAC(context.Background(), enf, req, []string{constvars.KonsulinRoleResearcher}, rbacClients{})

	require.Error(t, err)
	var denied *rbacDeniedError
	require.True(t, errors.As(err, &denied), "expected a typed rbacDeniedError, got %T", err)
}

// TestAuthErrorResponseMapsRBACDenialToForbidden covers the second assertion:
// the typed permission denial answers 403, not the legacy 401.
func TestAuthErrorResponseMapsRBACDenialToForbidden(t *testing.T) {
	mapped := authErrorResponse(&rbacDeniedError{err: errors.New("forbidden")})

	var customError *exceptions.CustomError
	require.True(t, errors.As(mapped, &customError))
	assert.Equal(t, http.StatusForbidden, customError.StatusCode)
	assert.Equal(t, constvars.ErrClientNotAuthorized, customError.ClientMessage)
}
