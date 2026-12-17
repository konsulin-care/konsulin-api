package api

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/middlewares"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// magicLinkPath is the key-protected magic-link creation route.
	magicLinkPath = "/api/v1/auth/magiclink"
	// magicLinkEmail is the address the capturing sender must receive.
	magicLinkEmail = "magiclink-scenario@example.com"
	// magicLinkOrganizationID is the organization used for org-scoped roles.
	magicLinkOrganizationID = "magiclink-org"
)

// TestMagicLinkCreationContract asserts the real magic-link controller creates
// a link for a superadmin request, rejects org-scoped roles without an
// organization, rejects invalid email or empty roles without contacting
// the sender, and rejects crafted phone input before it can reach the phone
// library (GHSA-374v-j3m9-frpm).
func TestMagicLinkCreationContract(t *testing.T) {
	harness.Scenario(t,
		"the real magic-link controller creates a link for a superadmin request and rejects invalid requests without contacting the sender",
		"superadmin request returns 200 and sends one magic link | org-scoped roles without organization return 400 | invalid email returns 400 | empty roles for an unknown user return 400 | crafted phone input returns 400 | rejected requests send nothing")
	// Not parallel on purpose: the production AuthController constructor is a
	// process-wide singleton, so the App that boots first owns the auth usecase
	// and the capturing sender for the whole test binary.
	app := harness.NewApp(t)
	key := app.Config.App.SuperadminAPIKey
	require.NotEmpty(t, key, "harness must configure a superadmin API key")

	tests := []struct {
		name       string
		body       string
		wantStatus int
		wantSent   bool
	}{
		{
			// The harness fake SuperTokens core initialises passwordless and
			// session only, so a role-assigning success would need the userroles
			// recipe in the harness; the accepted path here proves the request
			// reaches the real controller and the capturing sender.
			name: "superadmin creates a link",
			body: `{"email":"` + magicLinkEmail + `",` +
				`"roles":[],"organizationId":"` + magicLinkOrganizationID + `"}`,
			wantStatus: http.StatusOK,
			wantSent:   true,
		},
		{
			name:       "clinic admin without organization is rejected",
			body:       `{"email":"` + magicLinkEmail + `","roles":["Clinic Admin"]}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "researcher without organization is rejected",
			body:       `{"email":"` + magicLinkEmail + `","roles":["Researcher"]}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "invalid email is rejected",
			body:       `{"email":"not-an-email","roles":["Patient"]}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			// The fake SuperTokens core only knows email users, so an unknown
			// phone contact exercises the "new user requires roles" branch.
			name:       "empty roles for an unknown user are rejected",
			body:       `{"phoneNumber":"6281234567890","roles":[]}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			// phonenumbers.Parse panics on this RFC3966 shape before v1.8.1
			// (GHSA-374v-j3m9-frpm). Digit normalization keeps the markers away
			// from the library and length validation rejects what is left.
			name:       "rfc3966 crafted phone is rejected",
			body:       `{"phoneNumber":"5;phone-context=+1;tel:x","roles":["Patient"]}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			// One digit past the E.164 maximum: rejected before any phone handling.
			name:       "sixteen digit phone is rejected",
			body:       `{"phoneNumber":"6281234567890123","roles":["Patient"]}`,
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			harness.Scenario(t, tt.name, fmt.Sprintf("status is %d | magic link sent is %t", tt.wantStatus, tt.wantSent))
			app.Sender.Reset()

			status, _, body := app.As().WithHeader(middlewares.HeaderAPIKey, key).
				Do(http.MethodPost, magicLinkPath, []byte(tt.body))
			require.Equal(t, tt.wantStatus, status, "body: %v", body)

			inputs := app.Sender.Inputs()
			if !tt.wantSent {
				assert.Empty(t, inputs, "rejected request must not send a magic link")
				return
			}
			require.Len(t, inputs, 1, "accepted request must send exactly one magic link")
			assert.Equal(t, magicLinkEmail, inputs[0].Email, "sender must receive the request email")
			assert.NotEmpty(t, inputs[0].URL, "sender must receive a magic-link url")
		})
	}
}

// TestMagicLinkSuccessEnvelope asserts the accepted magic-link response is the
// standard success envelope carrying the canonical success message.
func TestMagicLinkSuccessEnvelope(t *testing.T) {
	harness.Scenario(t,
		"the accepted magic-link response is the standard success envelope carrying the canonical success message",
		"status is 200 | success is true | message is the canonical magic-link message")
	// Not parallel on purpose, see TestMagicLinkCreationContract.
	app := harness.NewApp(t)
	key := app.Config.App.SuperadminAPIKey
	require.NotEmpty(t, key, "harness must configure a superadmin API key")

	body := `{"email":"` + magicLinkEmail + `",` +
		`"roles":[],"organizationId":"` + magicLinkOrganizationID + `"}`
	status, _, decoded := app.As().WithHeader(middlewares.HeaderAPIKey, key).
		Do(http.MethodPost, magicLinkPath, []byte(body))
	require.Equal(t, http.StatusOK, status, "body: %v", decoded)

	envelope, ok := decoded.(map[string]any)
	require.True(t, ok, "success body must decode to an envelope, got: %v", decoded)
	assert.Equal(t, true, envelope["success"], "success envelope must report success=true")
	assert.Equal(t, constvars.MagicLinkSuccessMessage, envelope["message"],
		"success envelope must carry the canonical magic-link message")
}
