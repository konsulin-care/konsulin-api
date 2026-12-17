package e2e

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	// supertokenIdentifierSystem is the Patient identifier system the app
	// assigns from the SuperTokens user id.
	supertokenIdentifierSystem = "https://login.konsulin.care/userid"
	// patientRoleName is the role granted to invited patients.
	patientRoleName = "Patient"
)

// fhirSessionHeaders builds session headers for a FHIR request.
func fhirSessionHeaders(accessToken string) map[string]string {
	headers := sessionHeaders(accessToken)
	headers["Content-Type"] = fhirJSONContentType
	headers["Accept"] = fhirJSONContentType
	return headers
}

// jwtSubject returns the SuperTokens user id carried by the access token.
func jwtSubject(t *testing.T, token string) string {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		t.Fatalf("access token is not a JWT: %q", token)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode access token payload: %v", err)
	}
	var claims struct {
		Subject string `json:"sub"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		t.Fatalf("unmarshal access token payload: %v; payload: %s", err, raw)
	}
	if claims.Subject == "" {
		t.Fatalf("access token payload has no sub claim; payload: %s", raw)
	}
	return claims.Subject
}

// searchPatientID resolves the caller's Patient resource id through /fhir.
func searchPatientID(t *testing.T, ctx context.Context, app *appProcess, accessToken, userID string) string {
	t.Helper()
	identifier := url.QueryEscape(supertokenIdentifierSystem + "|" + userID)
	path := "/fhir/Patient?identifier=" + identifier
	resp, err := app.request(ctx, http.MethodGet, path, fhirSessionHeaders(accessToken), nil)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	if resp.status != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200; body: %s", path, resp.status, resp.body)
	}
	var bundle struct {
		Entry []struct {
			Resource struct {
				ID string `json:"id"`
			} `json:"resource"`
		} `json:"entry"`
	}
	if err := json.Unmarshal(resp.body, &bundle); err != nil {
		t.Fatalf("decode patient search: %v; body: %s", err, resp.body)
	}
	if len(bundle.Entry) != 1 || bundle.Entry[0].Resource.ID == "" {
		t.Fatalf("patient search returned %d entries; body: %s", len(bundle.Entry), resp.body)
	}
	return bundle.Entry[0].Resource.ID
}

// assertDenied asserts a request did not succeed and was rejected as forbidden.
func assertDenied(t *testing.T, label string, resp *httpResult) {
	t.Helper()
	if resp.status == http.StatusOK || resp.status == http.StatusCreated {
		t.Fatalf("%s = %d, want a rejection; body: %s", label, resp.status, resp.body)
	}
	if resp.status != http.StatusForbidden && resp.status != http.StatusUnauthorized {
		t.Fatalf("%s = %d, want 401 or 403; body: %s", label, resp.status, resp.body)
	}
}

// patientBody fetches the caller's own Patient resource as a mutable map.
func patientBody(t *testing.T, ctx context.Context, app *appProcess, accessToken, patientID string) map[string]any {
	t.Helper()
	path := "/fhir/Patient/" + patientID
	resp, err := app.request(ctx, http.MethodGet, path, fhirSessionHeaders(accessToken), nil)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	if resp.status != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200; body: %s", path, resp.status, resp.body)
	}
	var resource map[string]any
	if err := json.Unmarshal(resp.body, &resource); err != nil {
		t.Fatalf("decode patient: %v; body: %s", err, resp.body)
	}
	return resource
}

// TestPatientOwnershipJourney proves ownership on real Blaze: two invited
// patients reach their own Patient resource, a write to the other patient's
// resource is denied, and the caller's own access still works afterwards.
func TestPatientOwnershipJourney(t *testing.T) {
	s := requireStack(t)
	app := requireApp(t)
	scenario(t, "patient ownership enforcement",
		"each patient reaches their own Patient resource, a write to the other patient's resource is denied, and the caller's own access still works")

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	emailA := "e2e-owner-a-" + suffix + "@example.com"
	emailB := "e2e-owner-b-" + suffix + "@example.com"

	// Invite both patients through the superadmin magic-link endpoint.
	requestMagicLink(t, ctx, app, emailA, "", []string{patientRoleName})
	tokenA := signInWithRoles(t, ctx, s, app, emailA, patientRoleName)
	requestMagicLink(t, ctx, app, emailB, "", []string{patientRoleName})
	tokenB := signInWithRoles(t, ctx, s, app, emailB, patientRoleName)

	patientA := searchPatientID(t, ctx, app, tokenA, jwtSubject(t, tokenA))
	patientB := searchPatientID(t, ctx, app, tokenB, jwtSubject(t, tokenB))
	if patientA == patientB {
		t.Fatalf("both sessions resolved the same Patient %q", patientA)
	}

	// Patient A reads and writes their own resource.
	own := patientBody(t, ctx, app, tokenA, patientA)
	own["name"] = []map[string]any{{"family": "Ownership-" + suffix}}
	payload, err := json.Marshal(own)
	if err != nil {
		t.Fatalf("marshal own patient: %v", err)
	}
	ownResp, err := app.request(ctx, http.MethodPut, "/fhir/Patient/"+patientA,
		fhirSessionHeaders(tokenA), payload)
	if err != nil {
		t.Fatalf("PUT own patient: %v", err)
	}
	if ownResp.status != http.StatusOK {
		t.Fatalf("PUT /fhir/Patient/%s = %d, want 200; body: %s", patientA, ownResp.status, ownResp.body)
	}

	// The same caller cannot read or write patient B's resource.
	readOther, err := app.request(ctx, http.MethodGet, "/fhir/Patient/"+patientB,
		fhirSessionHeaders(tokenA), nil)
	if err != nil {
		t.Fatalf("GET other patient: %v", err)
	}
	assertDenied(t, "GET /fhir/Patient/<other>", readOther)

	writeOther, err := app.request(ctx, http.MethodPut, "/fhir/Patient/"+patientB,
		fhirSessionHeaders(tokenA), []byte(`{"resourceType":"Patient","id":"`+patientB+`"}`))
	if err != nil {
		t.Fatalf("PUT other patient: %v", err)
	}
	assertDenied(t, "PUT /fhir/Patient/<other>", writeOther)

	// After the denied attempts the caller still reads their own resource.
	patientBody(t, ctx, app, tokenA, patientA)

	// And patient B's own identity is untouched and still readable by B.
	patientBody(t, ctx, app, tokenB, patientB)
}
