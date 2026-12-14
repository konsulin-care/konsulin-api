package harness_test

import (
	"net/http"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestNewAppHealth asserts that the harness boots the real router and
// middleware chain and serves the liveness probe.
func TestNewAppHealth(t *testing.T) {
	t.Parallel()

	app := harness.NewApp(t)

	status, header, body := app.As(constvars.KonsulinRoleGuest).Do(http.MethodGet, "/health", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, "application/json", header.Get("Content-Type"))
	decoded, ok := body.(map[string]any)
	require.True(t, ok, "health body must decode to a JSON object")
	assert.Equal(t, "OK", decoded["status"])
}

// TestNewAppCasbinPolicy asserts that the real Casbin policy loaded by the
// harness authorises a Patient read and denies a Guest write with 403.
func TestNewAppCasbinPolicy(t *testing.T) {
	t.Parallel()

	app := harness.NewApp(t)

	patientStatus, _, _ := app.As(constvars.KonsulinRolePatient).Do(http.MethodGet, "/fhir/Observation", nil)
	require.Equal(t, http.StatusOK, patientStatus)

	guestStatus, _, _ := app.As(constvars.KonsulinRoleGuest).Do(http.MethodPost, "/fhir/Observation", []byte(`{}`))
	assert.Equal(t, http.StatusForbidden, guestStatus)
}

// TestNewAppProxiesToBlaze asserts that an authorised FHIR request reaches the
// fake Blaze server through the real proxy.
func TestNewAppProxiesToBlaze(t *testing.T) {
	t.Parallel()

	app := harness.NewApp(t)
	app.Blaze.ResetRequests()

	status, _, _ := app.As(constvars.KonsulinRolePatient).Do(http.MethodGet, "/fhir/Patient", nil)
	require.Equal(t, http.StatusOK, status)

	requests := app.Blaze.Requests()
	require.Len(t, requests, 1)
	assert.Equal(t, http.MethodGet, requests[0].Method)
	assert.Equal(t, "/fhir/Patient", requests[0].Path)
}
