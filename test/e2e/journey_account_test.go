package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	anonymousSessionPath      = "/api/v1/auth/anonymous-session"
	anonymousClaimPath        = "/api/v1/auth/anonymous/claim"
	privacyPurgePath          = "/api/v1/privacy/purge"
	emailExistsPath           = "/api/v1/auth/passwordless/email/exists"
	anonymousCookieName       = "anon_session"
	anonymousIdentifierSystem = "https://login.konsulin.care/guestid"
)

type anonymousSession struct {
	token   string
	guestID string
}

// TestAnonymousClaimJourney proves a guest can answer a questionnaire before
// signing in, and that the authenticated patient claims that response on real
// Blaze with author and subject rewritten to their own Patient.
func TestAnonymousClaimJourney(t *testing.T) {
	s := requireStack(t)
	app := requireApp(t)
	scenario(t, "anonymous questionnaire claim",
		"a guest questionnaire response is claimed on real Blaze with author and subject rewritten to the caller's Patient")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	email := "e2e-anonymous-" + suffix + "@example.com"
	guest := createAnonymousSession(t, ctx, app)
	responseID := submitAnonymousQuestionnaireResponse(t, ctx, app, guest.guestID)
	requestMagicLink(t, ctx, app, email, "", []string{patientRoleName})
	accessToken := signInWithRoles(t, ctx, s, app, email, patientRoleName)
	patientID := searchPatientID(t, ctx, app, accessToken, jwtSubject(t, accessToken))

	claimed := claimAnonymousResources(t, ctx, app, accessToken, guest.token)
	count, ok := claimed["count"].(float64)
	if !ok || count != 1 {
		t.Fatalf("claim count = %v, want 1; data: %v", claimed["count"], claimed)
	}
	refs, ok := claimed["referenceList"].([]any)
	if !ok || len(refs) != 1 || refs[0] != "QuestionnaireResponse/"+responseID {
		t.Fatalf("claim references = %v, want [QuestionnaireResponse/%s]", claimed["referenceList"], responseID)
	}

	read := readQuestionnaireResponse(t, ctx, app, accessToken, responseID)
	owner := "Patient/" + patientID
	if read.Author.Reference != owner || read.Subject.Reference != owner {
		t.Fatalf("claimed response author/subject = %q/%q, want %q",
			read.Author.Reference, read.Subject.Reference, owner)
	}
	if len(read.Identifier) != 0 && string(read.Identifier) != "null" {
		t.Fatalf("claimed response still carries an identifier: %s", read.Identifier)
	}
}

// TestPrivacyPurgeJourney proves DELETE /privacy/purge erases the patient's
// actively-owned FHIR data on real Blaze and leaves only the Patient shell.
func TestPrivacyPurgeJourney(t *testing.T) {
	s := requireStack(t)
	app := requireApp(t)
	scenario(t, "privacy purge",
		"DELETE /privacy/purge erases the patient's actively-owned FHIR data on real Blaze and leaves only a PII-free Patient shell")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	email := "e2e-purge-" + suffix + "@example.com"
	requestMagicLink(t, ctx, app, email, "", []string{patientRoleName})
	accessToken := signInWithRoles(t, ctx, s, app, email, patientRoleName)
	patientID := searchPatientID(t, ctx, app, accessToken, jwtSubject(t, accessToken))
	observationID := createPatientObservation(t, ctx, app, accessToken, patientID)
	if status, _ := blazeGet(t, ctx, s, "Observation/"+observationID); status != http.StatusOK {
		t.Fatalf("GET Blaze Observation/%s before purge = %d, want 200", observationID, status)
	}
	resp, err := app.request(ctx, http.MethodDelete, privacyPurgePath, sessionHeaders(accessToken), []byte("{}"))
	if err != nil {
		t.Fatalf("DELETE %s: %v", privacyPurgePath, err)
	}
	if resp.status != http.StatusOK {
		t.Fatalf("DELETE %s = %d, want 200; body: %s", privacyPurgePath, resp.status, resp.body)
	}
	if status, body := blazeGet(t, ctx, s, "Observation/"+observationID); status != http.StatusNotFound && status != http.StatusGone {
		t.Fatalf("GET Blaze Observation/%s after purge = %d, want 404/410; body: %s", observationID, status, body)
	}

	status, body := blazeGet(t, ctx, s, "Patient/"+patientID)
	if status != http.StatusOK {
		t.Fatalf("GET Blaze Patient/%s after purge = %d, want 200; body: %s", patientID, status, body)
	}
	var shell struct {
		Active *bool `json:"active"`
		Name   []any `json:"name"`
	}
	if err := json.Unmarshal(body, &shell); err != nil {
		t.Fatalf("decode patient shell: %v; body: %s", err, body)
	}
	if shell.Active == nil || *shell.Active || len(shell.Name) != 0 {
		t.Fatalf("patient shell is not PII-free: %s", body)
	}
}

// TestSuperadminCreatesMagicLinkForAnotherUser proves the superadmin API key
// can mint a magic link and provision a Patient account for another person.
func TestSuperadminCreatesMagicLinkForAnotherUser(t *testing.T) {
	requireStack(t)
	app := requireApp(t)
	scenario(t, "superadmin magic link provisioning",
		"the superadmin API key mints a magic link and provisions the invited Patient account")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	email := "e2e-magiclink-" + suffix + "@example.com"
	requestMagicLink(t, ctx, app, email, "", []string{patientRoleName})
	path := emailExistsPath + "?email=" + url.QueryEscape(email)
	resp, err := app.request(ctx, http.MethodGet, path, nil, nil)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	if resp.status != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200; body: %s", path, resp.status, resp.body)
	}
	var exists struct {
		Exists     bool     `json:"exists"`
		PatientIDs []string `json:"patientIds"`
	}
	if err := json.Unmarshal(resp.body, &exists); err != nil {
		t.Fatalf("decode email-exists response: %v; body: %s", err, resp.body)
	}
	if !exists.Exists || len(exists.PatientIDs) == 0 {
		t.Fatalf("magic link did not provision the invited user and Patient; body: %s", resp.body)
	}
}

// createAnonymousSession POSTs a fresh guest session.
func createAnonymousSession(t *testing.T, ctx context.Context, app *appProcess) anonymousSession {
	t.Helper()
	resp, err := app.request(ctx, http.MethodPost, anonymousSessionPath,
		map[string]string{"Content-Type": "application/json"}, []byte("{}"))
	if err != nil {
		t.Fatalf("POST %s: %v", anonymousSessionPath, err)
	}
	if resp.status != http.StatusOK {
		t.Fatalf("POST %s = %d, want 200; body: %s", anonymousSessionPath, resp.status, resp.body)
	}
	data := envelopeData(t, resp.body)
	token := dataString(t, data, "token")
	guestID := dataString(t, data, "guest_id")
	if cookie := anonymousCookie(resp.header); cookie != token {
		t.Fatalf("anon_session cookie = %q, want issued token %q", cookie, token)
	}
	return anonymousSession{token: token, guestID: guestID}
}

// submitAnonymousQuestionnaireResponse stores a guest-tagged response.
func submitAnonymousQuestionnaireResponse(t *testing.T, ctx context.Context, app *appProcess, guestID string) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"resourceType":  "QuestionnaireResponse",
		"status":        "completed",
		"questionnaire": "http://example.org/fhir/Questionnaire/e2e-anonymous",
		"identifier": map[string]string{
			"system": anonymousIdentifierSystem,
			"value":  guestID,
		},
		"item": []map[string]any{{
			"linkId": "q1",
			"answer": []map[string]string{{"valueString": "e2e guest answer"}},
		}},
	})
	if err != nil {
		t.Fatalf("marshal anonymous questionnaire response: %v", err)
	}
	resp, err := app.request(ctx, http.MethodPost, "/fhir/QuestionnaireResponse",
		map[string]string{"Content-Type": fhirJSONContentType, "Accept": fhirJSONContentType}, payload)
	if err != nil {
		t.Fatalf("POST /fhir/QuestionnaireResponse: %v", err)
	}
	if resp.status != http.StatusCreated {
		t.Fatalf("POST /fhir/QuestionnaireResponse = %d, want 201; body: %s", resp.status, resp.body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp.body, &created); err != nil {
		t.Fatalf("decode anonymous questionnaire response: %v; body: %s", err, resp.body)
	}
	if created.ID == "" {
		t.Fatalf("created anonymous questionnaire response has no id; body: %s", resp.body)
	}
	return created.ID
}

// claimAnonymousResources PATCHes the claim endpoint with the guest cookie.
func claimAnonymousResources(t *testing.T, ctx context.Context, app *appProcess, accessToken, anonToken string) map[string]any {
	t.Helper()
	headers := sessionHeaders(accessToken)
	headers["Cookie"] = anonymousCookieName + "=" + anonToken
	resp, err := app.request(ctx, http.MethodPatch, anonymousClaimPath, headers, []byte("{}"))
	if err != nil {
		t.Fatalf("PATCH %s: %v", anonymousClaimPath, err)
	}
	if resp.status != http.StatusOK {
		t.Fatalf("PATCH %s = %d, want 200; body: %s", anonymousClaimPath, resp.status, resp.body)
	}
	return envelopeData(t, resp.body)
}

type questionnaireResponseOwner struct {
	Author struct {
		Reference string `json:"reference"`
	} `json:"author"`
	Subject struct {
		Reference string `json:"reference"`
	} `json:"subject"`
	Identifier json.RawMessage `json:"identifier"`
}

func readQuestionnaireResponse(t *testing.T, ctx context.Context, app *appProcess, accessToken, responseID string) questionnaireResponseOwner {
	t.Helper()
	path := "/fhir/QuestionnaireResponse/" + responseID
	resp, err := app.request(ctx, http.MethodGet, path, fhirSessionHeaders(accessToken), nil)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	if resp.status != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200; body: %s", path, resp.status, resp.body)
	}
	var response questionnaireResponseOwner
	if err := json.Unmarshal(resp.body, &response); err != nil {
		t.Fatalf("decode questionnaire response: %v; body: %s", err, resp.body)
	}
	return response
}

// createPatientObservation stores an Observation owned by the patient.
func createPatientObservation(t *testing.T, ctx context.Context, app *appProcess, accessToken, patientID string) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"resourceType": "Observation",
		"status":       "final",
		"code":         map[string]string{"text": "E2E purge observation"},
		"subject":      map[string]string{"reference": "Patient/" + patientID},
		"valueString":  "e2e purge value",
	})
	if err != nil {
		t.Fatalf("marshal observation: %v", err)
	}
	resp, err := app.request(ctx, http.MethodPost, "/fhir/Observation", fhirSessionHeaders(accessToken), payload)
	if err != nil {
		t.Fatalf("POST /fhir/Observation: %v", err)
	}
	if resp.status != http.StatusCreated {
		t.Fatalf("POST /fhir/Observation = %d, want 201; body: %s", resp.status, resp.body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp.body, &created); err != nil {
		t.Fatalf("decode created observation: %v; body: %s", err, resp.body)
	}
	if created.ID == "" {
		t.Fatalf("created observation has no id; body: %s", resp.body)
	}
	return created.ID
}

func blazeGet(t *testing.T, ctx context.Context, s *stack, path string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.fhirURL+path, nil)
	if err != nil {
		t.Fatalf("build Blaze request: %v", err)
	}
	req.Header.Set("Accept", fhirJSONContentType)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET Blaze %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read Blaze %s: %v", path, err)
	}
	return resp.StatusCode, body
}

func anonymousCookie(header http.Header) string {
	for _, cookie := range header.Values("Set-Cookie") {
		name, value, found := strings.Cut(cookie, "=")
		if found && name == anonymousCookieName {
			return strings.Split(value, ";")[0]
		}
	}
	return ""
}
