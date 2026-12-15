package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"
)

const (
	// magicLinkPath is the superadmin API-key protected invitation endpoint.
	magicLinkPath = "/api/v1/auth/magiclink"
	// practitionerRolesPath registers a practitioner inside an organization.
	practitionerRolesPath = "/api/v1/organizations/%s/roles"
	// scheduleUnavailablePath blocks practitioner-role slots.
	scheduleUnavailablePath = "/api/v1/schedule/unavailable"
	// superadminAPIKeyEnv is the env var the app reads the key from.
	superadminAPIKeyEnv = "SUPERADMIN_API_KEY"
	// e2eSuperadminAPIKey is used when the environment carries no key.
	e2eSuperadminAPIKey = "e2e-superadmin-api-key-min-20-chars"
	// fhirJSONContentType is the media type Blaze expects.
	fhirJSONContentType = "application/fhir+json"
)

// init seeds the superadmin API key before TestMain boots the child binary.
// app_test.go forwards the parent environment, so setting it here makes the
// key visible both to the app and to the journeys.
func init() {
	if os.Getenv(superadminAPIKeyEnv) == "" {
		_ = os.Setenv(superadminAPIKeyEnv, e2eSuperadminAPIKey)
	}
}

// superadminKey returns the key configured for the running app.
func superadminKey(t *testing.T) string {
	t.Helper()
	key := os.Getenv(superadminAPIKeyEnv)
	if key == "" {
		t.Fatalf("%s is not set; the e2e init hook must seed it", superadminAPIKeyEnv)
	}
	return key
}

// superadminHeaders builds the API-key headers of a superadmin caller.
func superadminHeaders(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{
		"X-API-Key":    superadminKey(t),
		"Content-Type": fhirJSONContentType,
		"Accept":       fhirJSONContentType,
	}
}

// createOrganization creates an Organization through /fhir as superadmin.
func createOrganization(t *testing.T, ctx context.Context, app *appProcess, suffix string) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"resourceType": "Organization",
		"active":       true,
		"name":         "E2E Clinic " + suffix,
	})
	if err != nil {
		t.Fatalf("marshal organization: %v", err)
	}
	resp, err := app.request(ctx, http.MethodPost, "/fhir/Organization", superadminHeaders(t), payload)
	if err != nil {
		t.Fatalf("POST /fhir/Organization: %v", err)
	}
	if resp.status != http.StatusCreated {
		t.Fatalf("POST /fhir/Organization = %d, want 201; body: %s", resp.status, resp.body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp.body, &created); err != nil {
		t.Fatalf("decode organization: %v; body: %s", err, resp.body)
	}
	if created.ID == "" {
		t.Fatalf("created organization has no id; body: %s", resp.body)
	}
	return created.ID
}

// requestMagicLink has the superadmin mint an invitation for email with roles.
// A 500 is tolerated: in standalone mode the SuperTokens email sender is not
// configured, while role assignment and FHIR provisioning complete before the
// delivery attempt, which the follow-up session assertions prove.
func requestMagicLink(t *testing.T, ctx context.Context, app *appProcess, email, organizationID string, roles []string) {
	t.Helper()
	body := map[string]any{"email": email, "roles": roles}
	if organizationID != "" {
		body["organizationId"] = organizationID
	}
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal magic link request: %v", err)
	}
	resp, err := app.request(ctx, http.MethodPost, magicLinkPath, map[string]string{
		"X-API-Key":    superadminKey(t),
		"Content-Type": "application/json",
	}, payload)
	if err != nil {
		t.Fatalf("POST %s: %v", magicLinkPath, err)
	}
	if resp.status != http.StatusOK && resp.status != http.StatusInternalServerError {
		t.Fatalf("POST %s = %d, want 200 (or 500 when email delivery is unconfigured); body: %s",
			magicLinkPath, resp.status, resp.body)
	}
}

// signInWithRoles mints a code on the core for email and consumes it through
// the app, then asserts the session carries want.
func signInWithRoles(t *testing.T, ctx context.Context, s *stack, app *appProcess, email, want string) string {
	t.Helper()
	code := createSignInCode(t, ctx, s, email)
	token := consumeCode(t, ctx, app, code)
	if roles := jwtRoles(t, token); !containsRole(roles, want) {
		t.Fatalf("sign-in session roles = %v, want %q", roles, want)
	}
	return token
}

// envelopeData decodes the data object of a success envelope.
func envelopeData(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var envelope struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode envelope: %v; body: %s", err, body)
	}
	if !envelope.Success {
		t.Fatalf("envelope reports failure; body: %s", body)
	}
	return envelope.Data
}

// dataString reads a required string field from a decoded envelope.
func dataString(t *testing.T, data map[string]any, key string) string {
	t.Helper()
	value, ok := data[key].(string)
	if !ok || value == "" {
		t.Fatalf("envelope data has no %q string; data: %v", key, data)
	}
	return value
}

// registerPractitionerRole registers the role and returns its id.
func registerPractitionerRole(t *testing.T, ctx context.Context, app *appProcess, adminToken, organizationID, practitionerEmail string) string {
	t.Helper()
	registration := map[string]any{"email": practitionerEmail}
	payload, err := json.Marshal(registration)
	if err != nil {
		t.Fatalf("marshal role registration: %v", err)
	}
	path := fmt.Sprintf(practitionerRolesPath, organizationID)
	resp, err := app.request(ctx, http.MethodPost, path, sessionHeaders(adminToken), payload)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	if resp.status != http.StatusCreated {
		t.Fatalf("POST %s = %d, want 201; body: %s", path, resp.status, resp.body)
	}
	registered := envelopeData(t, resp.body)
	practitionerRoleID := dataString(t, registered, "practitionerRoleId")
	if _, ok := registered["scheduleId"].(string); !ok {
		t.Fatalf("registration data has no scheduleId; data: %v", registered)
	}
	return practitionerRoleID
}

// markDayUnavailable blocks a day and returns the first created Slot id.
func markDayUnavailable(t *testing.T, ctx context.Context, app *appProcess, practitionerToken, practitionerRoleID string) string {
	t.Helper()
	unavailable := map[string]any{
		"practitionerRoleIds": []string{practitionerRoleID},
		"reason":              "e2e annual leave",
		"allDay":              true,
		"date":                time.Now().UTC().AddDate(0, 0, 2).Format("2006-01-02"),
		"setStatus":           "busy-unavailable",
	}
	payload, err := json.Marshal(unavailable)
	if err != nil {
		t.Fatalf("marshal unavailability: %v", err)
	}
	resp, err := app.request(ctx, http.MethodPost, scheduleUnavailablePath, sessionHeaders(practitionerToken), payload)
	if err != nil {
		t.Fatalf("POST %s: %v", scheduleUnavailablePath, err)
	}
	if resp.status != http.StatusCreated {
		t.Fatalf("POST %s = %d, want 201; body: %s", scheduleUnavailablePath, resp.status, resp.body)
	}
	createdSlots, ok := envelopeData(t, resp.body)["createdSlots"].([]any)
	if !ok || len(createdSlots) == 0 {
		t.Fatalf("unavailability created no slots; body: %s", resp.body)
	}
	first, ok := createdSlots[0].(map[string]any)
	if !ok {
		t.Fatalf("createdSlots entry is not an object; body: %s", resp.body)
	}
	slotID, ok := first["id"].(string)
	if !ok || slotID == "" {
		t.Fatalf("createdSlots entry has no id; body: %s", resp.body)
	}
	return slotID
}

// assertSlotReadable reads the unavailable Slot through /fhir on real Blaze.
func assertSlotReadable(t *testing.T, ctx context.Context, app *appProcess, practitionerToken, slotID string) {
	t.Helper()
	slotResp, err := app.request(ctx, http.MethodGet, "/fhir/Slot/"+slotID,
		sessionHeaders(practitionerToken), nil)
	if err != nil {
		t.Fatalf("GET /fhir/Slot/%s: %v", slotID, err)
	}
	if slotResp.status != http.StatusOK {
		t.Fatalf("GET /fhir/Slot/%s = %d, want 200; body: %s", slotID, slotResp.status, slotResp.body)
	}
	var slot struct {
		ResourceType string `json:"resourceType"`
		ID           string `json:"id"`
		Status       string `json:"status"`
	}
	if err := json.Unmarshal(slotResp.body, &slot); err != nil {
		t.Fatalf("decode slot: %v; body: %s", err, slotResp.body)
	}
	if slot.ID != slotID || slot.Status != "busy-unavailable" {
		t.Fatalf("read-back slot = %+v, want id %q with status busy-unavailable", slot, slotID)
	}
}

// assertPractitionerRoleReadable reads the registered PractitionerRole via /fhir.
func assertPractitionerRoleReadable(t *testing.T, ctx context.Context, app *appProcess, practitionerToken, practitionerRoleID string) {
	t.Helper()
	roleResp, err := app.request(ctx, http.MethodGet, "/fhir/PractitionerRole/"+practitionerRoleID,
		sessionHeaders(practitionerToken), nil)
	if err != nil {
		t.Fatalf("GET /fhir/PractitionerRole/%s: %v", practitionerRoleID, err)
	}
	if roleResp.status != http.StatusOK {
		t.Fatalf("GET /fhir/PractitionerRole/%s = %d, want 200; body: %s",
			practitionerRoleID, roleResp.status, roleResp.body)
	}
	var role struct {
		ResourceType string `json:"resourceType"`
		ID           string `json:"id"`
	}
	if err := json.Unmarshal(roleResp.body, &role); err != nil {
		t.Fatalf("decode practitioner role: %v; body: %s", err, roleResp.body)
	}
	if role.ResourceType != "PractitionerRole" || role.ID != practitionerRoleID {
		t.Fatalf("read-back practitioner role = %+v, want id %q", role, practitionerRoleID)
	}
}

// TestPractitionerJourney proves the live clinic flow: a superadmin invites a
// practitioner and a clinic admin, the admin registers the practitioner role,
// the practitioner blocks a day, and the resulting Slot is readable via /fhir.
func TestPractitionerJourney(t *testing.T) {
	s := requireStack(t)
	app := requireApp(t)
	scenario(t, "practitioner clinic flow",
		"the practitioner flow completes: superadmin invites practitioner and clinic admin, the admin registers the role, the practitioner blocks a day, and the Slot is readable via /fhir")

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	practitionerEmail := "e2e-practitioner-" + suffix + "@example.com"
	adminEmail := "e2e-admin-" + suffix + "@example.com"

	// 1. Superadmin provisions the organization the admin will manage.
	organizationID := createOrganization(t, ctx, app, suffix)

	// 2. Superadmin creates a magic link for the practitioner ...
	requestMagicLink(t, ctx, app, practitionerEmail, "", []string{"Practitioner"})
	practitionerToken := signInWithRoles(t, ctx, s, app, practitionerEmail, "Practitioner")

	// 3. ... and for the clinic admin scoped to the organization.
	requestMagicLink(t, ctx, app, adminEmail, organizationID, []string{"Clinic Admin"})
	adminToken := signInWithRoles(t, ctx, s, app, adminEmail, "Clinic Admin")

	// 4. The clinic admin registers the practitioner role and its schedule.
	practitionerRoleID := registerPractitionerRole(t, ctx, app, adminToken, organizationID, practitionerEmail)

	// 5. The practitioner marks a full day unavailable on that role.
	slotID := markDayUnavailable(t, ctx, app, practitionerToken, practitionerRoleID)

	// 6. The unavailable slot is readable through /fhir on real Blaze.
	assertSlotReadable(t, ctx, app, practitionerToken, slotID)

	// 7. The registered PractitionerRole is readable through /fhir too.
	assertPractitionerRoleReadable(t, ctx, app, practitionerToken, practitionerRoleID)
}
