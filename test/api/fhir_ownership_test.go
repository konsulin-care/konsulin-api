package api

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit"
	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// ownershipPatientPath is the FHIR Patient instance path prefix.
	ownershipPatientPath = "/fhir/Patient/"
	// ownershipAppointmentPath is a Patient-readable search path.
	ownershipAppointmentPath = "/fhir/Appointment"
	// ownershipSortedAppointmentPath suppresses the fake Bundle total.
	ownershipSortedAppointmentPath = "/fhir/Appointment?_sort=id"
	// ownershipOwnedPatientID is the Patient the default patient session owns.
	ownershipOwnedPatientID = "patient-1"
	// ownershipOtherPatientID is another patient's resource id.
	ownershipOtherPatientID = "patient-2"
	// ownershipOtherPatientName marks the unowned Patient payload.
	ownershipOtherPatientName = "Other Family"
	// ownershipOwnedAppointmentID is an Appointment owned by the patient.
	ownershipOwnedAppointmentID = "appt-owned"
	// ownershipOtherAppointmentID is an Appointment owned by another patient.
	ownershipOtherAppointmentID = "appt-other"
	// ownershipConfirmedAppointmentID is an owned referenced Appointment.
	ownershipConfirmedAppointmentID = "appt-confirmed"
)

// TestFHIRSingleResourceOwnership asserts a patient may read their own Patient
// resource, while reading another patient's resource returns 403 and never
// returns the resource body.
func TestFHIRSingleResourceOwnership(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"a patient may read their own Patient resource while reading another patient's resource returns 403 and never returns the resource body",
		"the own Patient returns 200 and is returned by id | another patient's resource is denied with 401 or 403 and an error envelope | the forbidden Patient body is never returned")

	tests := []struct {
		name      string
		patientID string
		allowed   bool
	}{
		{name: "own resource is readable", patientID: ownershipOwnedPatientID, allowed: true},
		{name: "another patient's resource is forbidden", patientID: ownershipOtherPatientID, allowed: false},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			criteria := fmt.Sprintf("GET %s is denied with 401 or 403 and an error envelope | the forbidden Patient body is never returned", tt.patientID)
			if tt.allowed {
				criteria = fmt.Sprintf("GET %s returns 200 | the owned Patient is returned by id", tt.patientID)
			}
			harness.Scenario(t, tt.name, criteria)
			app := harness.NewApp(t, harness.WithBlaze(ownershipPatients(t)))

			status, _, body := app.As(constvars.KonsulinRolePatient).
				Do(http.MethodGet, ownershipPatientPath+tt.patientID, nil)

			if tt.allowed {
				require.Equal(t, http.StatusOK, status, "GET %s must return 200, body: %v", tt.patientID, body)
				resource, ok := body.(map[string]any)
				require.True(t, ok, "owned Patient must decode to an object: %v", body)
				assert.Equal(t, tt.patientID, resource["id"], "owned Patient must be returned")
				return
			}

			// The proxy maps an ownership denial through ErrAuthInvalidRole, so the
			// forbidden-family status is either 401 or 403 depending on the mapping.
			assert.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, status,
				"GET %s must be denied, body: %v", tt.patientID, body)
			assertErrorEnvelope(t, status, body)
			assert.NotContains(t, fmt.Sprint(body), ownershipOtherPatientName,
				"the forbidden Patient body must never be returned")
		})
	}
}

// TestFHIRBundleOwnershipFiltering asserts a search Bundle drops unowned
// entries, resets total only when it was present, and keeps a referenced entry
// only when ownership confirms it.
func TestFHIRBundleOwnershipFiltering(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"a search Bundle drops unowned entries, resets total only when it was present, and keeps a referenced entry only when ownership confirms it",
		"GET succeeds with 200 and a Bundle | only ownership-confirmed entries remain | unowned entries are dropped | a present total is reset to the entry count and an absent total stays absent")

	tests := []struct {
		name        string
		path        string
		wantTotal   bool
		wantEntries []string
	}{
		{
			name:        "present total is reset to the entry count",
			path:        ownershipAppointmentPath,
			wantTotal:   true,
			wantEntries: []string{ownershipOwnedAppointmentID, ownershipConfirmedAppointmentID},
		},
		{
			name:        "absent total stays absent",
			path:        ownershipSortedAppointmentPath,
			wantTotal:   false,
			wantEntries: []string{ownershipOwnedAppointmentID, ownershipConfirmedAppointmentID},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			criteria := fmt.Sprintf("GET %s returns 200 | entries are %v | total stays absent", tt.path, tt.wantEntries)
			if tt.wantTotal {
				criteria = fmt.Sprintf("GET %s returns 200 | entries are %v | total is reset to %d", tt.path, tt.wantEntries, len(tt.wantEntries))
			}
			harness.Scenario(t, tt.name, criteria)
			app := harness.NewApp(t, harness.WithBlaze(ownershipAppointments(t)), ownershipDualRoleIdentity())

			status, _, body := app.As(constvars.KonsulinRolePatient).Do(http.MethodGet, tt.path, nil)
			require.Equal(t, http.StatusOK, status, "GET %s must succeed, body: %v", tt.path, body)

			bundle := ownershipBundle(t, body)
			assert.ElementsMatch(t, tt.wantEntries, ownershipBundleEntryIDs(t, bundle),
				"the Bundle must keep only entries ownership confirms")
			assert.NotContains(t, ownershipBundleEntryIDs(t, bundle), ownershipOtherAppointmentID,
				"an unowned entry must be dropped even when an owned entry references it")

			total, hasTotal := bundle["total"]
			if tt.wantTotal {
				require.True(t, hasTotal, "a present total must stay present")
				assert.Equal(t, float64(len(tt.wantEntries)), total,
					"a present total must be reset to the filtered entry count")
				return
			}
			assert.False(t, hasTotal, "an absent total must stay absent after filtering")
		})
	}
}

// ownershipPatients seeds the fake Blaze with the two Patients every ownership
// case is built on.
// Parameters: t is the owning test.
// Returns: the seeded fake Blaze server.
func ownershipPatients(t *testing.T) *blazefake.Server {
	t.Helper()
	server := blazefake.NewStrict(t)
	server.Seed(map[string]any{
		"resourceType": constvars.ResourcePatient,
		"id":           ownershipOwnedPatientID,
		"name":         []any{map[string]any{"family": "Owned Family"}},
	})
	server.Seed(map[string]any{
		"resourceType": constvars.ResourcePatient,
		"id":           ownershipOtherPatientID,
		"name":         []any{map[string]any{"family": ownershipOtherPatientName}},
	})
	return server
}

// ownershipAppointments seeds the two Patients plus three Appointments: one
// owned, one owned and referenced by the owned Appointment, and one owned by
// another patient but referenced by the owned Appointment.
// Parameters: t is the owning test.
// Returns: the seeded fake Blaze server.
func ownershipAppointments(t *testing.T) *blazefake.Server {
	t.Helper()
	server := ownershipPatients(t)
	server.Seed(ownershipAppointment(ownershipOwnedAppointmentID, ownershipOwnedPatientID, true))
	server.Seed(ownershipAppointment(ownershipConfirmedAppointmentID, ownershipOwnedPatientID, false))
	server.Seed(ownershipAppointment(ownershipOtherAppointmentID, ownershipOtherPatientID, false))
	return server
}

// ownershipAppointment builds an Appointment owned by the given Patient. When
// referenced is true it also references the other two seeded Appointments.
// Parameters: id and patientID identify the resource owner; referenced controls
// the supportingInformation links.
// Returns: the Appointment payload.
func ownershipAppointment(id, patientID string, referenced bool) map[string]any {
	appointment := map[string]any{
		"resourceType": constvars.ResourceAppointment,
		"id":           id,
		"status":       "booked",
		"participant": []any{
			map[string]any{"actor": map[string]any{"reference": constvars.FHIRRefPrefixPatient + patientID}},
		},
	}
	if referenced {
		appointment["supportingInformation"] = []any{
			map[string]any{"reference": constvars.ResourceAppointment + "/" + ownershipConfirmedAppointmentID},
			map[string]any{"reference": constvars.ResourceAppointment + "/" + ownershipOtherAppointmentID},
		}
	}
	return appointment
}

// ownershipDualRoleIdentity makes the default patient session also hold the
// Practitioner role, which enables referenced-entry collection while the active
// FHIR identity stays the patient.
// Returns: the harness option.
func ownershipDualRoleIdentity() harness.Option {
	return harness.WithIdentity(constvars.KonsulinRolePatient, testkit.Identity{
		UserID:     "patient-user",
		Roles:      []string{constvars.KonsulinRolePatient, constvars.KonsulinRolePractitioner},
		ActiveRole: constvars.KonsulinRolePatient,
	})
}

// ownershipBundle decodes a response body as a FHIR Bundle.
// Parameters: t is the owning test, body is the decoded response body.
// Returns: the Bundle object.
func ownershipBundle(t *testing.T, body any) map[string]any {
	t.Helper()
	bundle, ok := body.(map[string]any)
	require.True(t, ok, "response must decode to a Bundle object: %v", body)
	assert.Equal(t, constvars.ResourceBundle, bundle["resourceType"], "response must be a Bundle")
	return bundle
}

// ownershipBundleEntryIDs returns the resource ids of every Bundle entry.
// Parameters: t is the owning test, bundle is the decoded Bundle.
// Returns: the entry resource ids.
func ownershipBundleEntryIDs(t *testing.T, bundle map[string]any) []string {
	t.Helper()
	entries, ok := bundle["entry"].([]any)
	require.True(t, ok, "Bundle must carry entries: %v", bundle)
	ids := make([]string, 0, len(entries))
	for _, raw := range entries {
		entry, ok := raw.(map[string]any)
		require.True(t, ok, "Bundle entry must decode to an object: %v", raw)
		resource, ok := entry["resource"].(map[string]any)
		require.True(t, ok, "Bundle entry must carry a resource: %v", entry)
		id, _ := resource["id"].(string)
		ids = append(ids, id)
	}
	return ids
}
