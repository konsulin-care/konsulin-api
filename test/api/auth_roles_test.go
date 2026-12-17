package api

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/controllers"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/supertokens/supertokens-golang/recipe/session/sessmodels"
	"go.uber.org/zap"
)

const (
	// emailExistsPath checks whether a passwordless user exists.
	emailExistsPath = "/api/v1/auth/passwordless/email/exists"
	// activeRolePath sets the active role on the session.
	activeRolePath = "/api/v1/auth/active-role"
	// knownEmail is the address the fake SuperTokens core always resolves.
	knownEmail = "patient@example.com"
)

// TestPasswordlessEmailExists asserts GET /api/v1/auth/passwordless/email/exists
// reports an existing passwordless user and rejects a missing or blank email
// with 400 before contacting the SuperTokens core.
//
// The fake SuperTokens core answers every non-empty address with the same user,
// so the not-found (exists=false) branch needs a real core and is covered by
// the e2e journey (T46) instead of this tier.
func TestPasswordlessEmailExists(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"GET /api/v1/auth/passwordless/email/exists reports an existing passwordless user and rejects a missing or blank email with 400 before contacting the SuperTokens core",
		"known email returns 200 with exists=true, status OK and patient and practitioner ids | missing email returns 400 | blank email returns 400 | rejections carry success=false and status_code 400")

	tests := []struct {
		name       string
		query      string
		wantStatus int
	}{
		{
			name:       "known email reports exists true",
			query:      "?email=" + url.QueryEscape(knownEmail),
			wantStatus: http.StatusOK,
		},
		{
			name:       "missing email is rejected",
			query:      "",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "blank email is rejected",
			query:      "?email=" + url.QueryEscape("   "),
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			criteria := fmt.Sprintf("status is %d | success is false and status_code is 400", tt.wantStatus)
			if tt.wantStatus == http.StatusOK {
				criteria = fmt.Sprintf("status is %d | exists is true and status is OK | patient ids and practitioner ids are present", tt.wantStatus)
			}
			harness.Scenario(t, tt.name, criteria)
			app := harness.NewApp(t)

			status, _, body := app.As().Do(http.MethodGet, emailExistsPath+tt.query, nil)
			require.Equal(t, tt.wantStatus, status, "body: %v", body)

			envelope, ok := body.(map[string]any)
			require.True(t, ok, "body must decode to a JSON object, got: %v", body)
			if tt.wantStatus == http.StatusBadRequest {
				assert.Equal(t, false, envelope["success"], "rejection must report success=false")
				assert.Equal(t, float64(http.StatusBadRequest), envelope["status_code"],
					"rejection must carry the 400 status code")
				return
			}
			assert.Equal(t, true, envelope["exists"], "a known email must report exists=true")
			assert.Equal(t, "OK", envelope["status"], "lookup must report status OK")
			assert.Contains(t, envelope, "patientIds", "lookup must carry the patient ids")
			assert.Contains(t, envelope, "practitionerIds", "lookup must carry the practitioner ids")
		})
	}
}

// recordingSessionReader serves one session container whose access token
// payload mutates on MergeIntoAccessTokenPayload, so a test can observe the
// active role the controller writes. It records whether a merge happened.
type recordingSessionReader struct {
	payload map[string]interface{}
	merges  int
}

// Get returns the reader's session container.
// Parameters: the request, response writer and required flag are ignored.
// Returns: the session container and a nil error.
func (r *recordingSessionReader) Get(_ *http.Request, _ http.ResponseWriter, _ bool) (sessmodels.SessionContainer, error) {
	return &sessmodels.TypeSessionContainer{
		GetUserID:             func() string { return "active-role-user" },
		GetAccessTokenPayload: func() map[string]interface{} { return r.payload },
		MergeIntoAccessTokenPayload: func(update map[string]interface{}) error {
			r.merges++
			for key, value := range update {
				r.payload[key] = value
			}
			return nil
		},
	}, nil
}

// newRecordingSessionReader builds a reader whose payload carries the given
// roles and (when non-empty) the given active role.
// Parameters: roles are the granted roles, activeRole the initial active role.
// Returns: the reader.
func newRecordingSessionReader(roles []string, activeRole string) *recordingSessionReader {
	roleValues := make([]interface{}, 0, len(roles))
	for _, role := range roles {
		roleValues = append(roleValues, role)
	}
	payload := map[string]interface{}{
		constvars.SupertokenPayloadRolesKey: map[string]interface{}{
			constvars.SupertokenPayloadRolesValueKey: roleValues,
		},
	}
	if activeRole != "" {
		payload[constvars.SupertokenPayloadActiveRoleKey] = activeRole
	}
	return &recordingSessionReader{payload: payload}
}

// installAuthSessionReader points the process-wide auth controller at reader
// and returns a cleanup that restores the previous seam.
// Parameters: t is the owning test, reader the session reader to inject.
// Returns: nothing; cleanup runs at test end.
func installAuthSessionReader(t *testing.T, reader *recordingSessionReader) {
	t.Helper()
	// NewAuthController is a process-wide singleton: the harness App has
	// already constructed it, so this returns that instance.
	ctrl := controllers.NewAuthController(zap.NewNop(), nil, nil)
	previous := ctrl.Sessions
	ctrl.Sessions = reader
	t.Cleanup(func() { ctrl.Sessions = previous })
}

// TestSetActiveRoleContract asserts POST /api/v1/auth/active-role accepts a
// role granted to the session, rejects an ungranted role without merging, and
// that a successful call carries the new active role in the session payload
// (the switch-active-role contract).
func TestSetActiveRoleContract(t *testing.T) {
	harness.Scenario(t,
		"POST /api/v1/auth/active-role accepts a role granted to the session and updates the active role in the session payload",
		"a granted role returns 200 with success=true and the canonical message | the payload is merged exactly once per switch | the session payload carries the new active role")
	// Not parallel on purpose: the auth controller is a process-wide singleton,
	// so the session seam it is given must not race with sibling tests.
	app := harness.NewApp(t)
	reader := newRecordingSessionReader(
		[]string{constvars.KonsulinRolePatient, constvars.KonsulinRolePractitioner},
		constvars.KonsulinRolePatient,
	)
	installAuthSessionReader(t, reader)

	status, _, body := app.As(constvars.KonsulinRolePatient).
		Do(http.MethodPost, activeRolePath, []byte(`{"role":"`+constvars.KonsulinRolePractitioner+`"}`))
	require.Equal(t, http.StatusOK, status, "body: %v", body)
	envelope, ok := body.(map[string]any)
	require.True(t, ok, "body must decode to an envelope, got: %v", body)
	assert.Equal(t, true, envelope["success"], "a granted role must report success=true")
	assert.Equal(t, "active role set", envelope["message"], "a granted role must report the canonical message")
	assert.Equal(t, 1, reader.merges, "a granted role must merge the payload exactly once")
	assert.Equal(t, constvars.KonsulinRolePractitioner,
		reader.payload[constvars.SupertokenPayloadActiveRoleKey],
		"switch-active-role must carry the new active role in the session payload")

	status, _, body = app.As(constvars.KonsulinRolePatient).
		Do(http.MethodPost, activeRolePath, []byte(`{"role":"`+constvars.KonsulinRolePatient+`"}`))
	require.Equal(t, http.StatusOK, status, "body: %v", body)
	assert.Equal(t, constvars.KonsulinRolePatient,
		reader.payload[constvars.SupertokenPayloadActiveRoleKey],
		"switching back must update the active role in the session payload")
	assert.Equal(t, 2, reader.merges, "each granted switch must merge the payload once")
}

// TestSetActiveRoleRejectsUngrantedRole asserts an ungranted role is rejected
// with the documented 400 and leaves the session payload untouched.
func TestSetActiveRoleRejectsUngrantedRole(t *testing.T) {
	harness.Scenario(t,
		"an ungranted role is rejected with the documented 400 and leaves the session payload untouched",
		"status is 400 | success is false | the payload is never merged | the active role stays unchanged")
	// Not parallel on purpose, see TestSetActiveRoleContract.
	app := harness.NewApp(t)
	reader := newRecordingSessionReader([]string{constvars.KonsulinRolePatient}, constvars.KonsulinRolePatient)
	installAuthSessionReader(t, reader)

	status, _, body := app.As(constvars.KonsulinRolePatient).
		Do(http.MethodPost, activeRolePath, []byte(`{"role":"Researcher"}`))
	require.Equal(t, http.StatusBadRequest, status, "body: %v", body)

	envelope, ok := body.(map[string]any)
	require.True(t, ok, "body must decode to an envelope, got: %v", body)
	assert.Equal(t, false, envelope["success"], "an ungranted role must report success=false")
	assert.Zero(t, reader.merges, "an ungranted role must not merge the payload")
	assert.Equal(t, constvars.KonsulinRolePatient,
		reader.payload[constvars.SupertokenPayloadActiveRoleKey],
		"an ungranted role must leave the active role unchanged")
}
