package api

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/konsulin-care/konsulin-api/internal/testkit"
	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// Role-scoping fixture ids shared by the role tests below.
	roleScopingPatientSelf       = "patient-self"
	roleScopingPatientOther      = "patient-other"
	roleScopingOwnPractitioner   = "Practitioner/practitioner-1"
	roleScopingOtherPractitioner = "Practitioner/practitioner-2"
	roleScopingScheduleOwn       = "sched-own"
	roleScopingScheduleOther     = "sched-other"
	roleScopingSlotOwn           = "slot-own"
	roleScopingSlotOther         = "slot-other"
	roleScopingAppointmentSelf   = "appt-self"
	roleScopingAppointmentOther  = "appt-other"
	roleScopingOrganization      = "org-managed"
	roleScopingCommunication     = "comm-research"
	roleScopingConsent           = "consent-patient"
)

// roleScopingRedactedKeys are the only Communication fields a researcher keeps.
var roleScopingRedactedKeys = []string{
	"resourceType", "id", "meta", "sender", "recipient", "sent", "received",
}

// roleScopingPractitionerRoles stubs the practitioner-role lookups the
// ownership engine performs when seeding a genuine practitioner session.
type roleScopingPractitionerRoles struct {
	contracts.PractitionerRoleFhirClient
}

// FindPractitionerRoleByPractitionerID returns no roles, keeping the
// practitioner's ownership scope to their own patient record.
// Parameters: ctx and practitionerID are unused.
// Returns: an empty role list and a nil error.
func (roleScopingPractitionerRoles) FindPractitionerRoleByPractitionerID(context.Context, string) ([]fhir_dto.PractitionerRole, error) {
	return nil, nil
}

// TestFHIRPractitionerRoleScoping asserts a Practitioner reads only their own
// schedule, slots and their own patient's resources: own scopes succeed and
// keep only owned entries, another patient's resource returns the error
// envelope.
func TestFHIRPractitionerRoleScoping(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"a Practitioner reads only their own schedule, slots and their own patient's resources",
		"own scopes return 200 and keep only the owned entry ids | the own Patient is returned | another patient's Patient is denied with an error envelope")

	tests := []struct {
		name string
		path string
		want []string
	}{
		{
			name: "own schedule by actor",
			path: "/fhir/Schedule?actor=" + roleScopingOwnPractitioner,
			want: []string{roleScopingScheduleOwn},
		},
		{
			name: "own slots by schedule",
			path: "/fhir/Slot?schedule=Schedule/" + roleScopingScheduleOwn,
			want: []string{roleScopingSlotOwn},
		},
		{
			name: "only resources owned by their patient",
			path: "/fhir/Appointment",
			want: []string{roleScopingAppointmentSelf},
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, tt.name,
				fmt.Sprintf("GET %s returns 200 | the returned entry ids are exactly %v", tt.path, tt.want))
			app := roleScopingApp(t, constvars.KonsulinRolePractitioner)
			status, _, body := app.As(constvars.KonsulinRolePractitioner).Do(http.MethodGet, tt.path, nil)
			require.Equal(t, http.StatusOK, status, "practitioner GET %s must succeed, body: %v", tt.path, body)
			assert.ElementsMatch(t, tt.want, ownershipBundleEntryIDs(t, ownershipBundle(t, body)),
				"practitioner GET %s must keep only the caller's own entries", tt.path)
		})
	}

	t.Run("own patient readable and another patient forbidden", func(t *testing.T) {
		t.Parallel()
		harness.Scenario(t, "own patient readable and another patient forbidden",
			fmt.Sprintf("GET /fhir/Patient/%s is 200 and returns that id | GET /fhir/Patient/%s is 401 or 403 with an error envelope", roleScopingPatientSelf, roleScopingPatientOther))
		app := roleScopingApp(t, constvars.KonsulinRolePractitioner)
		status, _, body := app.As(constvars.KonsulinRolePractitioner).
			Do(http.MethodGet, "/fhir/Patient/"+roleScopingPatientSelf, nil)
		require.Equal(t, http.StatusOK, status, "own Patient must be readable, body: %v", body)
		resource, ok := body.(map[string]any)
		require.True(t, ok, "owned Patient must decode to an object: %v", body)
		assert.Equal(t, roleScopingPatientSelf, resource["id"], "the practitioner's own Patient must be returned")
		roleScopingAssertDenied(t, app, constvars.KonsulinRolePractitioner, "/fhir/Patient/"+roleScopingPatientOther)
	})
}

// TestFHIRClinicAdminRoleScoping asserts a Clinic Admin is scoped to the
// organization resources it manages and is forbidden on clinical resources
// outside that scope.
func TestFHIRClinicAdminRoleScoping(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"a Clinic Admin is scoped to the organization resources it manages and forbidden on clinical resources outside that scope",
		"managed organization resources return 200 | Patient, Condition, Appointment and Consent are denied with an error envelope")

	allowed := []string{
		"/fhir/Organization", "/fhir/Organization/" + roleScopingOrganization,
		"/fhir/Location", "/fhir/HealthcareService", "/fhir/Practitioner",
	}
	for _, path := range allowed {
		path := path
		t.Run("managed "+path, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, "managed "+path, fmt.Sprintf("GET %s returns 200", path))
			app := roleScopingApp(t, constvars.KonsulinRoleClinicAdmin)
			status, _, body := app.As(constvars.KonsulinRoleClinicAdmin).Do(http.MethodGet, path, nil)
			require.Equal(t, http.StatusOK, status, "clinic admin GET %s must succeed, body: %v", path, body)
		})
	}

	outside := []string{"/fhir/Patient", "/fhir/Condition", "/fhir/Appointment", "/fhir/Consent"}
	for _, path := range outside {
		path := path
		t.Run("outside scope "+path, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, "outside scope "+path, fmt.Sprintf("GET %s is 401 or 403 with an error envelope", path))
			roleScopingAssertDenied(t, roleScopingApp(t, constvars.KonsulinRoleClinicAdmin), constvars.KonsulinRoleClinicAdmin, path)
		})
	}
}

// TestFHIRResearcherRoleScoping asserts a Researcher sees only consented data:
// patient-scoped Consent reads require ownership, research Communications are
// redacted to their envelope fields and Patient records are forbidden.
func TestFHIRResearcherRoleScoping(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"a Researcher sees only consented data",
		"patient-scoped Consent reads require ownership | research Communications are redacted to the envelope fields | ResearchStudy is readable | Patient is denied")

	t.Run("consent-scoped records require ownership", func(t *testing.T) {
		t.Parallel()
		harness.Scenario(t, "consent-scoped records require ownership",
			fmt.Sprintf("GET /fhir/Consent/%s is 401 or 403 with an error envelope", roleScopingConsent))
		app := roleScopingApp(t, constvars.KonsulinRoleResearcher)
		roleScopingAssertDenied(t, app, constvars.KonsulinRoleResearcher, "/fhir/Consent/"+roleScopingConsent)
	})

	t.Run("research communications are redacted", func(t *testing.T) {
		t.Parallel()
		harness.Scenario(t, "research communications are redacted",
			fmt.Sprintf("GET /fhir/Communication?topic=research is 200 | the single entry is %s | only %v are kept", roleScopingCommunication, roleScopingRedactedKeys))
		app := roleScopingApp(t, constvars.KonsulinRoleResearcher)
		status, _, body := app.As(constvars.KonsulinRoleResearcher).
			Do(http.MethodGet, "/fhir/Communication?topic=research", nil)
		require.Equal(t, http.StatusOK, status, "researcher GET /fhir/Communication must succeed, body: %v", body)

		entries, ok := body.(map[string]any)["entry"].([]any)
		require.True(t, ok, "Communication response must be a Bundle with entries: %v", body)
		require.Len(t, entries, 1, "the research Communication must be returned: %v", body)
		resource, ok := entries[0].(map[string]any)["resource"].(map[string]any)
		require.True(t, ok, "Bundle entry must carry a resource: %v", entries[0])
		assert.Equal(t, roleScopingCommunication, resource["id"], "the research Communication id must survive redaction")
		for key := range resource {
			assert.Contains(t, roleScopingRedactedKeys, key, "redacted Communication kept an unexpected field %q", key)
		}
	})

	t.Run("public research catalog is readable", func(t *testing.T) {
		t.Parallel()
		harness.Scenario(t, "public research catalog is readable", "GET /fhir/ResearchStudy returns 200")
		app := roleScopingApp(t, constvars.KonsulinRoleResearcher)
		status, _, body := app.As(constvars.KonsulinRoleResearcher).Do(http.MethodGet, "/fhir/ResearchStudy", nil)
		require.Equal(t, http.StatusOK, status, "researcher GET /fhir/ResearchStudy must succeed, body: %v", body)
	})

	t.Run("patient records are forbidden", func(t *testing.T) {
		t.Parallel()
		harness.Scenario(t, "patient records are forbidden", "GET /fhir/Patient is 401 or 403 with an error envelope")
		app := roleScopingApp(t, constvars.KonsulinRoleResearcher)
		roleScopingAssertDenied(t, app, constvars.KonsulinRoleResearcher, "/fhir/Patient")
	})
}

// TestFHIRGuestRoleScoping asserts a Guest reaches only the public resource set
// and is denied on scoped clinical resources.
func TestFHIRGuestRoleScoping(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"a Guest reaches only the public resource set",
		"public resources return 200 | scoped clinical resources are denied with an error envelope")

	public := []string{
		"/fhir/Questionnaire", "/fhir/ResearchStudy", "/fhir/Organization",
		"/fhir/Location", "/fhir/HealthcareService", "/fhir/Slot",
	}
	for _, path := range public {
		path := path
		t.Run("public "+path, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, "public "+path, fmt.Sprintf("GET %s returns 200", path))
			app := roleScopingApp(t, constvars.KonsulinRoleGuest)
			status, _, body := app.As().Do(http.MethodGet, path, nil)
			require.Equal(t, http.StatusOK, status, "guest GET %s must succeed, body: %v", path, body)
		})
	}

	scoped := []string{"/fhir/Patient", "/fhir/Appointment", "/fhir/Condition", "/fhir/Consent"}
	for _, path := range scoped {
		path := path
		t.Run("scoped "+path, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, "scoped "+path, fmt.Sprintf("GET %s is 401 or 403 with an error envelope", path))
			roleScopingAssertDenied(t, roleScopingApp(t, constvars.KonsulinRoleGuest), constvars.KonsulinRoleGuest, path)
		})
	}
}

// roleScopingApp boots the full stack with the seeded fake Blaze server and the
// single-role identity under test. The practitioner-role stub prevents the
// ownership engine's relationship seeding from reaching an unset client.
// Parameters: t is the owning test, role is the identity to register.
// Returns: the booted app.
func roleScopingApp(t *testing.T, role string) *harness.App {
	t.Helper()
	opts := []harness.Option{harness.WithBlaze(roleScopingBlaze(t))}
	switch role {
	case constvars.KonsulinRolePractitioner:
		opts = append(opts, harness.WithPatientID("practitioner-user", roleScopingPatientSelf))
	case constvars.KonsulinRoleClinicAdmin:
		opts = append(opts, roleScopingIdentity(role, "clinic-admin-user")...)
	case constvars.KonsulinRoleResearcher:
		opts = append(opts, roleScopingIdentity(role, "researcher-user")...)
	}
	app := harness.NewApp(t, opts...)
	app.Middlewares.PractitionerRoleFhirClient = roleScopingPractitionerRoles{}
	return app
}

// roleScopingIdentity registers one FHIR-identity role backed by the default
// Practitioner resource.
// Parameters: role is the role name, uid the SuperTokens user id.
// Returns: the harness options registering the session and its FHIR id.
func roleScopingIdentity(role, uid string) []harness.Option {
	return []harness.Option{
		harness.WithIdentity(role, testkit.Identity{UserID: uid, Roles: []string{role}, ActiveRole: role}),
		harness.WithPractitionerID(uid, "practitioner-1"),
	}
}

// roleScopingBlaze seeds the resources every role-scoping case is built on.
// Parameters: t is the owning test.
// Returns: the seeded strict fake Blaze server.
func roleScopingBlaze(t *testing.T) *blazefake.Server {
	t.Helper()
	server := blazefake.NewStrict(t)
	for _, seed := range roleScopingSeeds() {
		server.Seed(seed)
	}
	return server
}

// roleScopingSeeds builds the FHIR fixtures shared by every role-scoping case.
// Returns: the fixture resources.
func roleScopingSeeds() []map[string]any {
	patient := func(id string) map[string]any {
		return map[string]any{"resourceType": constvars.ResourcePatient, "id": id}
	}
	schedule := func(id, actor string) map[string]any {
		return map[string]any{
			"resourceType": constvars.ResourceSchedule, "id": id,
			"actor": []any{map[string]any{"reference": actor}},
		}
	}
	slot := func(id, scheduleID string) map[string]any {
		return map[string]any{
			"resourceType": constvars.ResourceSlot, "id": id, "status": "free",
			"schedule": map[string]any{"reference": "Schedule/" + scheduleID},
		}
	}
	appointment := func(id, patientID string) map[string]any {
		return map[string]any{
			"resourceType": constvars.ResourceAppointment, "id": id, "status": "booked",
			"participant": []any{map[string]any{
				"actor": map[string]any{"reference": constvars.FHIRRefPrefixPatient + patientID},
			}},
		}
	}
	return []map[string]any{
		patient(roleScopingPatientSelf),
		patient(roleScopingPatientOther),
		schedule(roleScopingScheduleOwn, roleScopingOwnPractitioner),
		schedule(roleScopingScheduleOther, roleScopingOtherPractitioner),
		slot(roleScopingSlotOwn, roleScopingScheduleOwn),
		slot(roleScopingSlotOther, roleScopingScheduleOther),
		appointment(roleScopingAppointmentSelf, roleScopingPatientSelf),
		appointment(roleScopingAppointmentOther, roleScopingPatientOther),
		{"resourceType": constvars.ResourceOrganization, "id": roleScopingOrganization},
		{
			"resourceType": constvars.ResourceCommunication, "id": roleScopingCommunication,
			"status": "completed", "topic": map[string]any{"text": "research"},
			"note": []any{map[string]any{"text": "clinical note that must be redacted"}},
		},
		{
			"resourceType": constvars.ResourceConsent, "id": roleScopingConsent, "status": "active",
			"patient": map[string]any{"reference": constvars.FHIRRefPrefixPatient + roleScopingPatientOther},
		},
	}
}

// roleScopingAssertDenied asserts the request is rejected with the error
// envelope and the resource body is never returned.
// Parameters: t is the owning test, app the booted stack, role the identity,
// path the request target.
func roleScopingAssertDenied(t *testing.T, app *harness.App, role, path string) {
	t.Helper()
	status, _, body := app.As(role).Do(http.MethodGet, path, nil)
	assert.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, status,
		"%s GET %s must be denied, body: %v", role, path, body)
	assertErrorEnvelope(t, status, body)
}
