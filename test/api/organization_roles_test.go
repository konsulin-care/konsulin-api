package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit"
	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// organizationRolesPath is the practitioner-role registration route.
	organizationRolesPath = "/api/v1/organizations/%s/roles"
	// organizationRolesIsolatedEnv marks the re-executed binary that owns the
	// process-wide organization controller and its FHIR clients.
	organizationRolesIsolatedEnv = "KONSULIN_TEST_ORGANIZATION_ROLES_ISOLATED"

	// organizationRolesManagedID is the organization the clinic admin manages.
	organizationRolesManagedID = "org-managed"
	// organizationRolesOtherID is an organization the clinic admin does not manage.
	organizationRolesOtherID = "org-other"
	// organizationRolesMissingID is an organization that does not exist in Blaze.
	organizationRolesMissingID = "org-missing"

	// organizationRolesAdminUID is the clinic admin's SuperTokens user id.
	organizationRolesAdminUID = "organization-admin-user"
	// organizationRolesAdminPractitionerID is the admin's Practitioner id.
	organizationRolesAdminPractitionerID = "organization-admin-practitioner"
	// organizationRolesAdminRoleID is the admin's administrative PractitionerRole id.
	organizationRolesAdminRoleID = "organization-admin-role"
	// organizationRolesTargetPractitionerID is the registered practitioner's id.
	organizationRolesTargetPractitionerID = "organization-target-practitioner"
	// organizationRolesTargetEmail resolves the target practitioner.
	organizationRolesTargetEmail = "organization-target@example.com"
	// organizationRolesUnknownEmail resolves no practitioner.
	organizationRolesUnknownEmail = "organization-unknown@example.com"
)

// TestOrganizationRolesContract asserts POST /organizations/{organizationId}/roles
// registers a practitioner, denies another organization's admin and maps failures.
func TestOrganizationRolesContract(t *testing.T) {
	harness.Scenario(t,
		"POST /organizations/{organizationId}/roles registers a practitioner, denies another organization's admin and maps failures",
		"a managed organization returns 201 with the resolved practitioner, role and schedule ids and one transaction bundle | another organization is 403 without writes | a missing organization is 500 | an unknown practitioner is 404 | a failed transaction is 500 with one attempted write")
	// The production organization controller and its usecase are process-wide
	// singletons bound to the first App that boots, so the scenario runs in a
	// re-executed binary where it owns them and its fake Blaze.
	if os.Getenv(organizationRolesIsolatedEnv) == "1" {
		runOrganizationRolesScenario(t)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestOrganizationRolesContract$")
	cmd.Env = append(os.Environ(), organizationRolesIsolatedEnv+"=1")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "isolated organization roles scenario failed:\n%s", out)
}

// runOrganizationRolesScenario runs every case against one dedicated App.
// Parameters: t is the child test owning the singletons and the fake Blaze.
func runOrganizationRolesScenario(t *testing.T) {
	magicLink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(magicLink.Close)

	app := harness.NewApp(t,
		harness.WithBlaze(organizationRolesBlaze(t)),
		harness.WithIdentity(constvars.KonsulinRoleClinicAdmin, testkit.Identity{
			UserID:     organizationRolesAdminUID,
			Roles:      []string{constvars.KonsulinRoleClinicAdmin},
			ActiveRole: constvars.KonsulinRoleClinicAdmin,
		}),
		harness.WithPractitionerID(organizationRolesAdminUID, organizationRolesAdminPractitionerID),
	)
	// The magic-link retry only succeeds when the local endpoint is reachable;
	// point the auth call at this stub so an unknown email reaches the retry.
	app.Config.App.BaseUrl = magicLink.URL

	t.Run("clinic admin registers a practitioner role and schedule", func(t *testing.T) {
		harness.Scenario(t, "clinic admin registers a practitioner role and schedule",
			"status is 201 with success=true | data carries the resolved practitioner id and non-empty role and schedule ids | exactly one transaction bundle is posted with a PUT PractitionerRole and a PUT Schedule referencing the practitioner and managed organization")
		app.Blaze.ResetRequests()

		status, _, body := app.As(constvars.KonsulinRoleClinicAdmin).Do(
			http.MethodPost,
			fmt.Sprintf(organizationRolesPath, organizationRolesManagedID),
			[]byte(`{"email":"`+organizationRolesTargetEmail+`"}`),
		)
		require.Equal(t, http.StatusCreated, status, "registration must succeed, body: %v", body)

		envelope, ok := body.(map[string]any)
		require.True(t, ok, "registration body must decode to an envelope, got: %v", body)
		assert.Equal(t, true, envelope["success"], "registration must report success=true")
		data, ok := envelope["data"].(map[string]any)
		require.True(t, ok, "registration envelope must carry data, got: %v", envelope)
		practitionerID, _ := data["practitionerId"].(string)
		practitionerRoleID, _ := data["practitionerRoleId"].(string)
		scheduleID, _ := data["scheduleId"].(string)
		assert.Equal(t, organizationRolesTargetPractitionerID, practitionerID,
			"registration must return the resolved practitioner id")
		assert.NotEmpty(t, practitionerRoleID, "registration must return a PractitionerRole id")
		assert.NotEmpty(t, scheduleID, "registration must return a Schedule id")

		posts := organizationRolesTransactions(app)
		require.Len(t, posts, 1, "registration must post exactly one transaction bundle")
		bundle := organizationRolesBundleFrom(t, posts[0].Body)
		require.Len(t, bundle.Entry, 2, "the transaction must carry a PractitionerRole and a Schedule")

		roleEntry := bundle.entryByType(t, constvars.ResourcePractitionerRole)
		assert.Equal(t, http.MethodPut, roleEntry.Request.Method, "PractitionerRole must be written with PUT")
		assert.Equal(t, constvars.ResourcePractitionerRole+"/"+practitionerRoleID, roleEntry.Request.URL,
			"the PractitionerRole PUT must target the returned id")
		assert.Equal(t, constvars.ResourcePractitionerRole, roleEntry.Resource.ResourceType)
		assert.Equal(t, "Practitioner/"+organizationRolesTargetPractitionerID, roleEntry.Resource.Practitioner.Reference,
			"the PractitionerRole must reference the resolved practitioner")
		assert.Equal(t, "Organization/"+organizationRolesManagedID, roleEntry.Resource.Organization.Reference,
			"the PractitionerRole must reference the managed organization")

		scheduleEntry := bundle.entryByType(t, constvars.ResourceSchedule)
		assert.Equal(t, http.MethodPut, scheduleEntry.Request.Method, "Schedule must be written with PUT")
		assert.Equal(t, constvars.ResourceSchedule+"/"+scheduleID, scheduleEntry.Request.URL,
			"the Schedule PUT must target the returned id")
		assert.Equal(t, constvars.ResourceSchedule, scheduleEntry.Resource.ResourceType)
		assert.ElementsMatch(t, []string{
			"Practitioner/" + organizationRolesTargetPractitionerID,
			constvars.ResourcePractitionerRole + "/" + practitionerRoleID,
		}, scheduleEntry.actorReferences(), "the Schedule must reference the practitioner and role")
	})

	t.Run("clinic admin of another organization is denied without writes", func(t *testing.T) {
		harness.Scenario(t, "clinic admin of another organization is denied without writes",
			"status is 403 with an error envelope | no transaction is written to Blaze")
		app.Blaze.ResetRequests()

		status, _, body := app.As(constvars.KonsulinRoleClinicAdmin).Do(
			http.MethodPost,
			fmt.Sprintf(organizationRolesPath, organizationRolesOtherID),
			[]byte(`{"email":"`+organizationRolesTargetEmail+`"}`),
		)
		require.Equal(t, http.StatusForbidden, status, "another organization must be forbidden, body: %v", body)
		assertErrorEnvelope(t, status, body)
		assert.Empty(t, organizationRolesTransactions(app), "a denied registration must not write to Blaze")
	})

	t.Run("unknown organization maps to an error", func(t *testing.T) {
		harness.Scenario(t, "unknown organization maps to an error",
			"status is 500 with an error envelope | no transaction is written to Blaze")
		app.Blaze.ResetRequests()

		status, _, body := app.As(constvars.KonsulinRoleClinicAdmin).Do(
			http.MethodPost,
			fmt.Sprintf(organizationRolesPath, organizationRolesMissingID),
			[]byte(`{"email":"`+organizationRolesTargetEmail+`"}`),
		)
		require.Equal(t, http.StatusInternalServerError, status, "a missing organization must fail, body: %v", body)
		assertErrorEnvelope(t, status, body)
		assert.Empty(t, organizationRolesTransactions(app), "a missing organization must not write to Blaze")
	})

	t.Run("unknown practitioner maps to not found", func(t *testing.T) {
		harness.Scenario(t, "unknown practitioner maps to not found",
			"status is 404 with an error envelope | no transaction is written to Blaze")
		app.Blaze.ResetRequests()

		status, _, body := app.As(constvars.KonsulinRoleClinicAdmin).Do(
			http.MethodPost,
			fmt.Sprintf(organizationRolesPath, organizationRolesManagedID),
			[]byte(`{"email":"`+organizationRolesUnknownEmail+`"}`),
		)
		require.Equal(t, http.StatusNotFound, status, "an unknown practitioner must be not found, body: %v", body)
		assertErrorEnvelope(t, status, body)
		assert.Empty(t, organizationRolesTransactions(app), "an unknown practitioner must not write to Blaze")
	})

	t.Run("failed transaction maps to an error", func(t *testing.T) {
		harness.Scenario(t, "failed transaction maps to an error",
			"status is 500 with an error envelope | exactly one failed transaction is attempted")
		app.Blaze.ResetRequests()
		app.Blaze.Fail("/fhir", http.StatusInternalServerError, map[string]any{
			"resourceType": "OperationOutcome",
			"issue": []any{map[string]any{
				"severity": "error", "code": "exception", "diagnostics": "transaction rejected",
			}},
		})

		status, _, body := app.As(constvars.KonsulinRoleClinicAdmin).Do(
			http.MethodPost,
			fmt.Sprintf(organizationRolesPath, organizationRolesManagedID),
			[]byte(`{"email":"`+organizationRolesTargetEmail+`"}`),
		)
		require.Equal(t, http.StatusInternalServerError, status, "a failed transaction must fail, body: %v", body)
		assertErrorEnvelope(t, status, body)
		assert.Len(t, organizationRolesTransactions(app), 1, "the failed transaction must still be attempted")
	})
}

// organizationRolesBlaze seeds the orgs, managing admin and target practitioner.
func organizationRolesBlaze(t *testing.T) *blazefake.Server {
	t.Helper()
	server := blazefake.NewStrict(t)
	server.Seed(map[string]any{"resourceType": constvars.ResourceOrganization, "id": organizationRolesManagedID})
	server.Seed(map[string]any{"resourceType": constvars.ResourceOrganization, "id": organizationRolesOtherID})
	server.Seed(map[string]any{
		"resourceType": constvars.ResourcePractitioner,
		"id":           organizationRolesAdminPractitionerID,
		"identifier": []any{map[string]any{
			"system": constvars.FhirSupertokenSystemIdentifier,
			"value":  organizationRolesAdminUID,
		}},
	})
	server.Seed(map[string]any{
		"resourceType": constvars.ResourcePractitionerRole,
		"id":           organizationRolesAdminRoleID,
		"active":       true,
		"practitioner": map[string]any{"reference": "Practitioner/" + organizationRolesAdminPractitionerID},
		"organization": map[string]any{"reference": "Organization/" + organizationRolesManagedID},
		"code": []any{map[string]any{
			"coding": []any{map[string]any{"code": constvars.FhirPractitionerRoleCodeAdministrativeStaff}},
		}},
	})
	server.Seed(map[string]any{
		"resourceType": constvars.ResourcePractitioner,
		"id":           organizationRolesTargetPractitionerID,
		"email":        organizationRolesTargetEmail,
	})
	return server
}

// organizationRolesTransactions returns the recorded transaction POSTs.
func organizationRolesTransactions(app *harness.App) []blazefake.Recorded {
	matching := make([]blazefake.Recorded, 0)
	for _, recorded := range app.Blaze.Requests() {
		if recorded.Method == http.MethodPost && recorded.Path == "/fhir" {
			matching = append(matching, recorded)
		}
	}
	return matching
}

type organizationRolesBundle struct {
	ResourceType string                   `json:"resourceType"`
	Type         string                   `json:"type"`
	Entry        []organizationRolesEntry `json:"entry"`
}

type organizationRolesEntry struct {
	Request  organizationRolesRequest  `json:"request"`
	Resource organizationRolesResource `json:"resource"`
}

type organizationRolesRequest struct {
	Method string `json:"method"`
	URL    string `json:"url"`
}

type organizationRolesResource struct {
	ResourceType string                       `json:"resourceType"`
	ID           string                       `json:"id"`
	Practitioner organizationRolesReference   `json:"practitioner"`
	Organization organizationRolesReference   `json:"organization"`
	Actor        []organizationRolesReference `json:"actor"`
}

type organizationRolesReference struct {
	Reference string `json:"reference"`
}

// organizationRolesBundleFrom decodes a recorded transaction bundle.
func organizationRolesBundleFrom(t *testing.T, body []byte) organizationRolesBundle {
	t.Helper()
	var bundle organizationRolesBundle
	require.NoError(t, json.Unmarshal(body, &bundle), "transaction bundle must be JSON: %s", body)
	assert.Equal(t, constvars.ResourceBundle, bundle.ResourceType, "registration must post a Bundle")
	assert.Equal(t, "transaction", bundle.Type, "registration must post a transaction bundle")
	return bundle
}

// entryByType returns the transaction entry carrying the given resource type.
func (b organizationRolesBundle) entryByType(t *testing.T, resourceType string) organizationRolesEntry {
	t.Helper()
	for _, entry := range b.Entry {
		if entry.Resource.ResourceType == resourceType {
			return entry
		}
	}
	require.FailNow(t, "transaction bundle has no entry", "missing resource type %s", resourceType)
	return organizationRolesEntry{}
}

// actorReferences returns the actor reference strings of a Schedule entry.
func (e organizationRolesEntry) actorReferences() []string {
	references := make([]string, 0, len(e.Resource.Actor))
	for _, actor := range e.Resource.Actor {
		references = append(references, actor.Reference)
	}
	return references
}
