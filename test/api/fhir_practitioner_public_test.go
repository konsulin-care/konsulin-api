package api

import (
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
	practitionerPublicOther  = "prac-other"
	practitionerPublicRole   = "role-public"
	practitionerResearcherID = "prac-researcher"
	practitionerAdminID      = "prac-admin"
)

// publicPractitionerFields is the field set every role sees.
var publicPractitionerFields = []string{
	"resourceType", "id", "meta", "name", "photo", "gender", "qualification", "communication",
}

// privatePractitionerFields are owner-only fields the fixture carries.
var privatePractitionerFields = []string{"active", "telecom", "address", "birthDate", "identifier"}

// practitionerResource renders a full Practitioner fixture.
// Parameters: id is the Practitioner id.
// Returns: the resource map.
func practitionerResource(id string) map[string]any {
	return map[string]any{
		"resourceType": constvars.ResourcePractitioner,
		"id":           id,
		"meta":         map[string]any{"versionId": "1"},
		"active":       true,
		"name":         []any{map[string]any{"given": []any{"Ada"}, "family": "Lovelace"}},
		"telecom":      []any{map[string]any{"system": "email", "value": "ada@example.com"}},
		"address":      []any{map[string]any{"line": []any{"1 Main Street"}}},
		"gender":       "female",
		"birthDate":    "1990-01-01",
		"photo":        []any{map[string]any{"url": "https://example.com/ada.png"}},
		"qualification": []any{
			map[string]any{"code": map[string]any{"text": "MD"}},
		},
		"communication": []any{map[string]any{"coding": []any{
			map[string]any{"system": "urn:ietf:bcp:47", "code": "en"},
		}}},
		"identifier": []any{map[string]any{"system": "https://example.com/mrn", "value": "123"}},
	}
}

// practitionerPublicApp seeds the directory and registers the role identities.
// Parameters: t is the owning test.
// Returns: the booted app.
func practitionerPublicApp(t *testing.T) *harness.App {
	t.Helper()
	server := blazefake.NewStrict(t)
	for _, id := range []string{"practitioner-1", practitionerResearcherID, practitionerAdminID, practitionerPublicOther} {
		server.Seed(practitionerResource(id))
	}
	server.Seed(map[string]any{
		"resourceType": constvars.ResourcePractitionerRole,
		"id":           practitionerPublicRole,
		"active":       true,
		"practitioner": map[string]any{"reference": constvars.FHIRRefPrefixPractitioner + practitionerPublicOther},
	})
	app := harness.NewApp(t,
		harness.WithBlaze(server),
		harness.WithIdentity(constvars.KonsulinRoleResearcher, testkit.Identity{
			UserID:     "researcher-user",
			Roles:      []string{constvars.KonsulinRoleResearcher},
			ActiveRole: constvars.KonsulinRoleResearcher,
		}),
		harness.WithPractitionerID("researcher-user", practitionerResearcherID),
		harness.WithIdentity(constvars.KonsulinRoleClinicAdmin, testkit.Identity{
			UserID:     "clinic-admin-user",
			Roles:      []string{constvars.KonsulinRoleClinicAdmin},
			ActiveRole: constvars.KonsulinRoleClinicAdmin,
		}),
		harness.WithPractitionerID("clinic-admin-user", practitionerAdminID),
		harness.WithIdentity(constvars.KonsulinRoleSuperadmin, testkit.Identity{
			UserID:     "superadmin-user",
			Roles:      []string{constvars.KonsulinRoleSuperadmin},
			ActiveRole: constvars.KonsulinRoleSuperadmin,
		}),
	)
	app.Middlewares.PractitionerRoleFhirClient = roleScopingPractitionerRoles{}
	return app
}

// assertPractitionerRepresentation asserts the public or full field shape.
// Parameters: t is the owning test; body is the decoded resource; full selects
// the owner representation.
func assertPractitionerRepresentation(t *testing.T, body any, full bool) {
	t.Helper()
	resource, ok := body.(map[string]any)
	require.True(t, ok, "Practitioner must decode to an object: %v", body)
	for _, field := range publicPractitionerFields {
		assert.Contains(t, resource, field, "public field %q must be present", field)
	}
	if full {
		for _, field := range privatePractitionerFields {
			assert.Contains(t, resource, field, "owner field %q must be present", field)
		}
		return
	}
	for _, field := range privatePractitionerFields {
		assert.NotContains(t, resource, field, "non-owner must not see %q", field)
	}
}

// TestFHIRPractitionerPublicByID is the T5 by-id assertion: non-owners get the
// public representation and owners, Clinic Admin and Superadmin get full fields.
func TestFHIRPractitionerPublicByID(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"Practitioner by-id reads are public but field-reduced for non-owners",
		"Guest, Patient, Researcher and a non-owner Practitioner see only public fields | the owner, Clinic Admin and Superadmin see full fields")

	tests := []struct {
		name     string
		role     string
		target   string
		wantFull bool
	}{
		{name: "guest", role: constvars.KonsulinRoleGuest, target: practitionerPublicOther},
		{name: "patient", role: constvars.KonsulinRolePatient, target: practitionerPublicOther},
		{name: "researcher", role: constvars.KonsulinRoleResearcher, target: practitionerPublicOther},
		{name: "non-owner practitioner", role: constvars.KonsulinRolePractitioner, target: practitionerPublicOther},
		{name: "owner practitioner", role: constvars.KonsulinRolePractitioner, target: "practitioner-1", wantFull: true},
		{name: "owner researcher", role: constvars.KonsulinRoleResearcher, target: practitionerResearcherID, wantFull: true},
		{name: "clinic admin", role: constvars.KonsulinRoleClinicAdmin, target: practitionerPublicOther, wantFull: true},
		{name: "superadmin", role: constvars.KonsulinRoleSuperadmin, target: practitionerPublicOther, wantFull: true},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, tc.name, "the representation matches the caller's access")
			app := practitionerPublicApp(t)
			status, _, body := app.As(tc.role).
				Do(http.MethodGet, "/fhir/Practitioner/"+tc.target, nil)
			require.Equal(t, http.StatusOK, status, "body: %v", body)
			assertPractitionerRepresentation(t, body, tc.wantFull)
		})
	}
}

// TestFHIRPractitionerPublicInclude is the T5 include assertion: a non-owner
// PractitionerRole include returns the Practitioner reduced to public fields.
func TestFHIRPractitionerPublicInclude(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"a PractitionerRole include returns the Practitioner reduced for non-owners",
		"the matched role and the included Practitioner are both returned | the included Practitioner keeps only public fields")

	for _, role := range []string{
		constvars.KonsulinRoleGuest,
		constvars.KonsulinRolePatient,
		constvars.KonsulinRoleResearcher,
	} {
		role := role
		t.Run(role, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, "include as "+role, "the include is reduced to public fields")
			app := practitionerPublicApp(t)
			path := "/fhir/PractitionerRole?_id=" + practitionerPublicRole + "&_include=PractitionerRole:practitioner"
			status, _, body := app.As(role).Do(http.MethodGet, path, nil)
			require.Equal(t, http.StatusOK, status, "body: %v", body)

			bundle, ok := body.(map[string]any)
			require.True(t, ok, "response must be a Bundle: %v", body)
			entries, ok := bundle["entry"].([]any)
			require.True(t, ok, "Bundle must carry entries: %v", bundle)
			require.Len(t, entries, 2, "role and included Practitioner must both survive")

			var practitioner map[string]any
			for _, entry := range entries {
				typed, ok := entry.(map[string]any)
				require.True(t, ok, "entry must be an object: %v", entry)
				resource, ok := typed["resource"].(map[string]any)
				require.True(t, ok, "entry must carry a resource: %v", typed)
				if resource["resourceType"] == constvars.ResourcePractitioner {
					practitioner = resource
				}
			}
			require.NotNil(t, practitioner, "the included Practitioner must be present")
			assertPractitionerRepresentation(t, practitioner, false)
		})
	}
}
