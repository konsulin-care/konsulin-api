package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// anonymousSessionPath creates (or reuses) the guest session cookie.
	anonymousSessionPath = "/api/v1/auth/anonymous-session"
	// anonymousClaimPath claims the guest session's FHIR resources.
	anonymousClaimPath = "/api/v1/auth/anonymous/claim"
	// anonymousNoSessionIdentity is an unregistered identity name, so the
	// request reaches the stack without any session.
	anonymousNoSessionIdentity = "no-session"
	// anonymousClaimIsolatedEnv marks the re-executed binary that runs the
	// claim scenario, see TestAnonymousClaimMovesResponses.
	anonymousClaimIsolatedEnv = "KONSULIN_TEST_ANONYMOUS_CLAIM_ISOLATED"
	// anonymousResponseID is the seeded QuestionnaireResponse resource id.
	anonymousResponseID = "qr-anonymous-1"
)

// TestAnonymousSessionIssuesGuestToken asserts POST /auth/anonymous-session
// hands out a Guest session token, its guest id and the anon_session cookie.
func TestAnonymousSessionIssuesGuestToken(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"POST /auth/anonymous-session hands out a Guest session token, its guest id and the anon_session cookie",
		"status is 200 with success=true | a non-empty token, guest id and Guest role are issued | is_new is true | the anon_session cookie carries the issued token")

	app := harness.NewApp(t)
	status, header, body := app.As(anonymousNoSessionIdentity).
		Do(http.MethodPost, anonymousSessionPath, nil)
	require.Equal(t, http.StatusOK, status, "body: %v", body)

	envelope, ok := body.(map[string]any)
	require.True(t, ok, "anonymous-session body must decode to an envelope, got: %v", body)
	assert.Equal(t, true, envelope["success"], "anonymous-session must report success=true")

	data, ok := envelope["data"].(map[string]any)
	require.True(t, ok, "anonymous-session envelope must carry data, got: %v", envelope)
	token, _ := data["token"].(string)
	assert.NotEmpty(t, token, "anonymous-session must issue a token")
	assert.NotEmpty(t, data["guest_id"], "anonymous-session must issue a guest id")
	assert.Equal(t, true, data["is_new"], "a fresh anonymous-session must be new")
	assert.Equal(t, "guest", data["role"], "anonymous-session must issue the Guest role")

	cookie := anonSessionCookie(header)
	assert.Equal(t, token, cookie, "the anon_session cookie must carry the issued token")
}

// TestAnonymousClaimRejections asserts a claim without a session is rejected
// and an authenticated claim without anonymous data is a no-op that never
// writes to FHIR.
func TestAnonymousClaimRejections(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"a claim without a session is rejected and an authenticated claim without anonymous data is a no-op that never writes to FHIR",
		"the rejection and the no-op return their documented status | neither writes a transaction to FHIR")

	tests := []struct {
		name       string
		identity   string
		cookie     string
		wantStatus int
	}{
		{
			name:       "claim without a session is rejected",
			identity:   anonymousNoSessionIdentity,
			cookie:     constvars.AnonymousSessionCookieName + "=anything",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "claim without anonymous data is a no-op",
			identity:   constvars.KonsulinRolePatient,
			wantStatus: http.StatusNoContent,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, tt.name, fmt.Sprintf("status is %d | no transaction is posted to FHIR", tt.wantStatus))
			app := harness.NewApp(t)
			app.Blaze.ResetRequests()

			request := app.As(tt.identity)
			if tt.cookie != "" {
				request = request.WithHeader("Cookie", tt.cookie)
			}
			status, _, body := request.DoRaw(http.MethodPatch, anonymousClaimPath, nil)
			require.Equal(t, tt.wantStatus, status, "body: %s", body)
			assert.Empty(t, transactionPosts(app), "a rejected or empty claim must not write to FHIR")
		})
	}
}

// TestAnonymousClaimMovesResponses asserts the real claim controller moves the
// anonymous user's QuestionnaireResponses to the authenticated owner with a
// transaction PUT bundle recorded on the fake Blaze.
func TestAnonymousClaimMovesResponses(t *testing.T) {
	harness.Scenario(t,
		"the real claim controller moves the anonymous user's QuestionnaireResponses to the authenticated owner with a transaction PUT bundle",
		"the claim returns 200 with success=true, claimed=true and count 1 | exactly one transaction bundle posts a PUT for the QuestionnaireResponse | subject and author move to the authenticated Patient | the anonymous identifier is dropped | a claim without data moves nothing")
	// The production auth usecase and auth controller are process-wide
	// singletons bound to the first App that boots, so the claim scenario runs
	// in a re-executed binary where it owns those singletons and its fake Blaze.
	if os.Getenv(anonymousClaimIsolatedEnv) == "1" {
		runAnonymousClaimScenario(t)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestAnonymousClaimMovesResponses$")
	cmd.Env = append(os.Environ(), anonymousClaimIsolatedEnv+"=1")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "isolated claim scenario failed:\n%s", out)
}

// runAnonymousClaimScenario runs the claim journey against one dedicated App.
// Parameters: t is the child test owning the singletons and the fake Blaze.
func runAnonymousClaimScenario(t *testing.T) {
	app := harness.NewApp(t)

	status, header, body := app.As(anonymousNoSessionIdentity).
		Do(http.MethodPost, anonymousSessionPath, nil)
	require.Equal(t, http.StatusOK, status, "body: %v", body)
	token := anonSessionCookie(header)
	require.NotEmpty(t, token, "anonymous-session must issue an anon_session cookie")

	app.Blaze.Seed(map[string]any{
		"resourceType": constvars.ResourceQuestionnaireResponse,
		"id":           anonymousResponseID,
		"status":       "completed",
		"identifier": map[string]any{
			"system": constvars.AnonymousSessionIdentifierSystem,
			"value":  guestIDFromEnvelope(t, body),
		},
	})
	app.Blaze.ResetRequests()

	status, _, claimed := app.As(constvars.KonsulinRolePatient).
		WithHeader("Cookie", constvars.AnonymousSessionCookieName+"="+token).
		Do(http.MethodPatch, anonymousClaimPath, nil)
	require.Equal(t, http.StatusOK, status, "body: %v", claimed)

	envelope, ok := claimed.(map[string]any)
	require.True(t, ok, "claim body must decode to an envelope, got: %v", claimed)
	assert.Equal(t, true, envelope["success"], "claim must report success=true")
	data, ok := envelope["data"].(map[string]any)
	require.True(t, ok, "claim envelope must carry data, got: %v", envelope)
	assert.Equal(t, true, data["claimed"], "claim must report the resources as claimed")
	assert.Equal(t, float64(1), data["count"], "claim must move exactly one QuestionnaireResponse")
	assert.Equal(t, []any{constvars.ResourceQuestionnaireResponse + "/" + anonymousResponseID},
		data["referenceList"], "claim must list the moved resources")

	posts := transactionPosts(app)
	require.Len(t, posts, 1, "claim must post exactly one transaction bundle")
	entry := firstTransactionEntry(t, posts[0].Body)
	assert.Equal(t, http.MethodPut, entry.Request.Method, "claim entries must use PUT")
	assert.Equal(t, constvars.ResourceQuestionnaireResponse+"/"+anonymousResponseID, entry.Request.URL,
		"claim entry must target the QuestionnaireResponse")
	assert.Equal(t, defaultPatientRef, entry.Resource.Subject.Reference,
		"claim must move the subject to the authenticated Patient")
	assert.Equal(t, defaultPatientRef, entry.Resource.Author.Reference,
		"claim must move the author to the authenticated Patient")
	assert.Nil(t, entry.Resource.Identifier, "claim must drop the anonymous identifier")

	assertNoAnonymousDataClaimIsNoop(t, app)
}

// assertNoAnonymousDataClaimIsNoop claims a fresh guest session without any
// FHIR data and asserts the usecase answers with an empty result and writes
// nothing to FHIR.
// Parameters: t is the owning test, app the isolated app.
func assertNoAnonymousDataClaimIsNoop(t *testing.T, app *harness.App) {
	t.Helper()
	app.Blaze.ResetRequests()

	status, header, body := app.As(anonymousNoSessionIdentity).
		Do(http.MethodPost, anonymousSessionPath, nil)
	require.Equal(t, http.StatusOK, status, "body: %v", body)
	token := anonSessionCookie(header)
	require.NotEmpty(t, token, "anonymous-session must issue an anon_session cookie")

	status, _, claimed := app.As(constvars.KonsulinRolePatient).
		WithHeader("Cookie", constvars.AnonymousSessionCookieName+"="+token).
		Do(http.MethodPatch, anonymousClaimPath, nil)
	require.Equal(t, http.StatusOK, status, "body: %v", claimed)

	envelope, ok := claimed.(map[string]any)
	require.True(t, ok, "claim body must decode to an envelope, got: %v", claimed)
	data, ok := envelope["data"].(map[string]any)
	require.True(t, ok, "claim envelope must carry data, got: %v", envelope)
	assert.Equal(t, float64(0), data["count"], "a claim without anonymous data must move nothing")
	assert.Empty(t, transactionPosts(app), "a claim without anonymous data must not write to FHIR")
}

// transactionEntry is one entry of the claim transaction bundle.
type transactionEntry struct {
	Request  transactionRequest  `json:"request"`
	Resource transactionResource `json:"resource"`
}

// transactionRequest is the request block of a transaction entry.
type transactionRequest struct {
	Method string `json:"method"`
	URL    string `json:"url"`
}

// transactionResource is the subset of the moved QuestionnaireResponse the
// claim must rewrite.
type transactionResource struct {
	Subject    reference       `json:"subject"`
	Author     reference       `json:"author"`
	Identifier *map[string]any `json:"identifier"`
}

// reference is a FHIR reference.
type reference struct {
	Reference string `json:"reference"`
}

// transactionPosts returns the recorded POSTs to the FHIR base endpoint.
// Parameters: app is the app whose fake Blaze recorded the requests.
// Returns: the matching recorded requests.
func transactionPosts(app *harness.App) []blazefake.Recorded {
	matching := make([]blazefake.Recorded, 0)
	for _, recorded := range app.Blaze.Requests() {
		if recorded.Method == http.MethodPost && recorded.Path == "/fhir" {
			matching = append(matching, recorded)
		}
	}
	return matching
}

// firstTransactionEntry decodes the bundle body and returns its first entry.
// Parameters: t is the owning test, body the recorded transaction bundle.
// Returns: the first entry.
func firstTransactionEntry(t *testing.T, body []byte) transactionEntry {
	t.Helper()
	var bundle struct {
		ResourceType string             `json:"resourceType"`
		Type         string             `json:"type"`
		Entry        []transactionEntry `json:"entry"`
	}
	require.NoError(t, json.Unmarshal(body, &bundle), "transaction bundle must be JSON: %s", body)
	assert.Equal(t, constvars.ResourceBundle, bundle.ResourceType, "claim must post a Bundle")
	assert.Equal(t, "transaction", bundle.Type, "claim must post a transaction bundle")
	require.Len(t, bundle.Entry, 1, "claim must post exactly one entry")
	return bundle.Entry[0]
}

// anonSessionCookie reads the anon_session cookie value from the response.
// Parameters: header is the response header.
// Returns: the cookie value, empty when the cookie is absent.
func anonSessionCookie(header http.Header) string {
	for _, cookie := range header.Values("Set-Cookie") {
		name, value, found := strings.Cut(cookie, "=")
		if found && name == constvars.AnonymousSessionCookieName {
			return strings.Split(value, ";")[0]
		}
	}
	return ""
}

// guestIDFromEnvelope extracts the guest id from the anonymous-session body.
// Parameters: t is the owning test, body the decoded response body.
// Returns: the guest id.
func guestIDFromEnvelope(t *testing.T, body any) string {
	t.Helper()
	envelope, ok := body.(map[string]any)
	require.True(t, ok, "anonymous-session body must decode to an envelope, got: %v", body)
	data, ok := envelope["data"].(map[string]any)
	require.True(t, ok, "anonymous-session envelope must carry data, got: %v", envelope)
	guestID, _ := data["guest_id"].(string)
	require.NotEmpty(t, guestID, "anonymous-session must issue a guest id")
	return guestID
}
