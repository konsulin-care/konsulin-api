package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	// consumePath is the app's real passwordless consume endpoint.
	consumePath = "/api/v1/auth/signinup/code/consume"
	// signoutPath is the SuperTokens sign-out endpoint mounted by the app.
	signoutPath = "/api/v1/auth/signout"
	// patientRole is the role the consume flow grants to a fresh user.
	patientRole = "Patient"
)

// signInCode is the pair needed to consume a magic link through the app.
type signInCode struct {
	PreAuthSessionID string `json:"preAuthSessionId"`
	LinkCode         string `json:"linkCode"`
}

// TestMagicLinkJourney proves the live auth journey end to end: a Patient is
// created through /fhir, a code minted in the SuperTokens core is consumed
// through the real endpoint into a session carrying the granted roles, and the
// session is rejected after sign-out.
func TestMagicLinkJourney(t *testing.T) {
	s := requireStack(t)
	app := requireApp(t)
	scenario(t, "magic link sign-in and sign-out",
		"the minted code is consumed into a session carrying the granted roles, and the session is rejected after sign-out")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	email := "e2e-journey-" + suffix + "@example.com"

	// 1. Create a Patient through /fhir as an unauthenticated (Guest) caller.
	created := createGuestPatient(t, ctx, app, suffix)

	// 2. Mint a magic-link code directly on the core, bypassing the app.
	code := createSignInCode(t, ctx, s, email)

	// 3. Consume it through the app's real endpoint into a header-mode session.
	accessToken := consumeCode(t, ctx, app, code)

	// 4. The session must carry the roles granted on consume.
	roles := jwtRoles(t, accessToken)
	if !containsRole(roles, patientRole) {
		t.Fatalf("sign-in session roles = %v, want %q", roles, patientRole)
	}

	// 5. Sign out and prove the same token no longer authenticates.
	signOut(t, ctx, app, accessToken)
	assertRejected(t, ctx, app, accessToken, created)
}

// createGuestPatient POSTs a Patient through /fhir without a session, which
// the RBAC policy allows for the Guest role.
func createGuestPatient(t *testing.T, ctx context.Context, app *appProcess, suffix string) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"resourceType": "Patient",
		"name": []map[string]any{{
			"family": "E2E-" + suffix,
			"given":  []string{"Journey"},
		}},
	})
	if err != nil {
		t.Fatalf("marshal patient: %v", err)
	}
	resp, err := app.request(ctx, http.MethodPost, "/fhir/Patient",
		map[string]string{"Content-Type": "application/fhir+json"}, payload)
	if err != nil {
		t.Fatalf("POST /fhir/Patient: %v", err)
	}
	if resp.status != http.StatusCreated {
		t.Fatalf("POST /fhir/Patient = %d, want 201; body: %s", resp.status, resp.body)
	}
	var patient struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp.body, &patient); err != nil {
		t.Fatalf("decode created patient: %v; body: %s", err, resp.body)
	}
	if patient.ID == "" {
		t.Fatalf("created patient has no id; body: %s", resp.body)
	}
	return patient.ID
}

// createSignInCode asks the SuperTokens core for a passwordless code, the same
// call the core makes when a magic link is generated.
func createSignInCode(t *testing.T, ctx context.Context, s *stack, email string) signInCode {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"email": email})
	if err != nil {
		t.Fatalf("marshal code request: %v", err)
	}
	url := s.coreURL + "/public/recipe/signinup/code"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("build core request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("rid", "passwordless")
	req.Header.Set("api-key", s.coreAPIKey)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create sign-in code: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read code response: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create sign-in code = %d; body: %s", resp.StatusCode, body)
	}
	var code signInCode
	if err := json.Unmarshal(body, &code); err != nil {
		t.Fatalf("decode code response: %v; body: %s", err, body)
	}
	if code.PreAuthSessionID == "" || code.LinkCode == "" {
		t.Fatalf("code response missing fields: %s", body)
	}
	return code
}

// consumeCode consumes the magic link through the app and returns the access
// token issued in header mode.
func consumeCode(t *testing.T, ctx context.Context, app *appProcess, code signInCode) string {
	t.Helper()
	payload, err := json.Marshal(map[string]string{
		"preAuthSessionId": code.PreAuthSessionID,
		"linkCode":         code.LinkCode,
	})
	if err != nil {
		t.Fatalf("marshal consume request: %v", err)
	}
	resp, err := app.request(ctx, http.MethodPost, consumePath, map[string]string{
		"Content-Type": "application/json",
		"st-auth-mode": "header",
	}, payload)
	if err != nil {
		t.Fatalf("POST %s: %v", consumePath, err)
	}
	if resp.status != http.StatusOK {
		t.Fatalf("POST %s = %d, want 200; body: %s", consumePath, resp.status, resp.body)
	}
	token := resp.header.Get("St-Access-Token")
	if token == "" {
		t.Fatalf("consume response carries no St-Access-Token; headers: %v", resp.header)
	}
	return token
}

// jwtRoles decodes the SuperTokens access token payload and returns its roles.
func jwtRoles(t *testing.T, token string) []string {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		t.Fatalf("access token is not a JWT: %q", token)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode access token payload: %v", err)
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		t.Fatalf("unmarshal access token payload: %v; payload: %s", err, raw)
	}
	roleClaim, ok := claims["st-role"].(map[string]any)
	if !ok {
		t.Fatalf("access token payload has no st-role claim: %v", claims)
	}
	values, ok := roleClaim["v"].([]any)
	if !ok {
		t.Fatalf("st-role claim has no v list: %v", roleClaim)
	}
	roles := make([]string, 0, len(values))
	for _, value := range values {
		if role, ok := value.(string); ok {
			roles = append(roles, role)
		}
	}
	return roles
}

// containsRole reports whether the role list contains want.
func containsRole(roles []string, want string) bool {
	for _, role := range roles {
		if role == want {
			return true
		}
	}
	return false
}

// signOut revokes the session through the app.
func signOut(t *testing.T, ctx context.Context, app *appProcess, accessToken string) {
	t.Helper()
	resp, err := app.request(ctx, http.MethodPost, signoutPath, sessionHeaders(accessToken), []byte("{}"))
	if err != nil {
		t.Fatalf("POST %s: %v", signoutPath, err)
	}
	if resp.status != http.StatusOK {
		t.Fatalf("POST %s = %d, want 200; body: %s", signoutPath, resp.status, resp.body)
	}
}

// assertRejected proves the signed-out access token no longer authenticates a
// protected FHIR read.
func assertRejected(t *testing.T, ctx context.Context, app *appProcess, accessToken, patientID string) {
	t.Helper()
	resp, err := app.request(ctx, http.MethodGet, "/fhir/Patient/"+patientID, sessionHeaders(accessToken), nil)
	if err != nil {
		t.Fatalf("GET /fhir/Patient/%s: %v", patientID, err)
	}
	if resp.status != http.StatusUnauthorized {
		t.Fatalf("GET /fhir/Patient/%s after sign-out = %d, want 401; body: %s",
			patientID, resp.status, resp.body)
	}
}
