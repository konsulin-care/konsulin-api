package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/konsulin-care/konsulin-api/internal/pkg/ownership"
	"github.com/konsulin-care/konsulin-api/internal/testkit"
	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	contextPatientID      = "patient-1"
	contextPractitionerID = "practitioner-1"
	contextScheduleID     = "sched-context"
	contextAppointmentID  = "appt-context"
	contextCommsPath      = "/fhir/Communication"
	contextOwnSenderPath  = contextCommsPath + "?sender=Patient/" + contextPatientID
	contextOwnRecipPath   = contextCommsPath + "?recipient=Patient/" + contextPatientID
	contextResearchPath   = contextCommsPath + "?topic=research"
)

// contextLookupClient issues the ownership-context lookups against the fake
// Blaze server and records them there. It embeds the production interfaces so
// methods outside this test fail loudly if ever called.
type contextLookupClient struct {
	contracts.PatientFhirClient
	contracts.PractitionerFhirClient
	contracts.PractitionerRoleFhirClient
	baseURL string
}

func (c *contextLookupClient) FindPatientByIdentifier(ctx context.Context, identifier string) ([]fhir_dto.Patient, error) {
	if err := c.get(ctx, constvars.ResourcePatient, url.Values{"identifier": {identifier}}); err != nil {
		return nil, err
	}
	return []fhir_dto.Patient{{ID: contextPatientID}}, nil
}

func (c *contextLookupClient) FindPractitionerByIdentifier(ctx context.Context, system, value string) ([]fhir_dto.Practitioner, error) {
	identifier := system + "|" + value
	if err := c.get(ctx, constvars.ResourcePractitioner, url.Values{"identifier": {identifier}}); err != nil {
		return nil, err
	}
	return []fhir_dto.Practitioner{{ID: contextPractitionerID}}, nil
}

func (c *contextLookupClient) FindPractitionerRoleByPractitionerID(ctx context.Context, practitionerID string) ([]fhir_dto.PractitionerRole, error) {
	query := url.Values{"practitioner": {constvars.ResourcePractitioner + "/" + practitionerID}}
	if err := c.get(ctx, constvars.ResourcePractitionerRole, query); err != nil {
		return nil, err
	}
	return nil, nil
}

// get performs one GET against the fake Blaze server.
func (c *contextLookupClient) get(ctx context.Context, resourceType string, query url.Values) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.baseURL+"/"+resourceType+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	return nil
}

// TestFHIRContextOwnershipLookups asserts building the ownership context seeds
// the caller's own Patient by supertoken identifier and the practitioner's
// PractitionerRole by practitioner reference on the fake Blaze server.
func TestFHIRContextOwnershipLookups(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"building the ownership context seeds the caller's own Patient by supertoken identifier and the practitioner's PractitionerRole by practitioner reference on the fake Blaze server",
		"the practitioner reads their own Patient with 200 | the ownership context looks the Patient up by supertoken identifier on Blaze | the ownership context looks the PractitionerRole up by practitioner on Blaze")

	app := contextApp(t, contextBlaze(t), nil)
	status, _, body := app.As(constvars.KonsulinRolePractitioner).
		Do(http.MethodGet, "/fhir/Patient/"+contextPatientID, nil)
	require.Equal(t, http.StatusOK, status, "the practitioner must read their own Patient, body: %v", body)

	identifier := contextQuery(t, app, constvars.ResourcePatient, "identifier")
	assert.Contains(t, identifier, constvars.FhirSupertokenSystemIdentifier+"|practitioner-user",
		"the ownership context must look the Patient up by supertoken identifier on Blaze")
	practitioner := contextQuery(t, app, constvars.ResourcePractitionerRole, "practitioner")
	assert.Contains(t, practitioner, "Practitioner/"+contextPractitionerID,
		"the ownership context must look the PractitionerRole up by practitioner on Blaze")
}

// TestFHIRCommunicationRedaction asserts Communication responses are reduced to
// the ownership rule's RedactKeep fields unless the query carries the caller's
// own sender or recipient reference.
func TestFHIRCommunicationRedaction(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"Communication responses are reduced to the ownership rule's RedactKeep fields unless the query carries the caller's own sender or recipient reference",
		"each search returns 200 with entries | an own sender or recipient search keeps the full fields status and note | a redacted Communication keeps only RedactKeep fields and drops status and note")

	tests := []struct {
		name   string
		role   string
		roles  []string
		active string
		path   string
		full   bool
	}{
		{"own sender keeps full fields", constvars.KonsulinRolePatient, []string{constvars.KonsulinRolePatient, constvars.KonsulinRoleResearcher}, constvars.KonsulinRolePatient, contextOwnSenderPath, true},
		{"own recipient keeps full fields", constvars.KonsulinRolePatient, []string{constvars.KonsulinRolePatient, constvars.KonsulinRoleResearcher}, constvars.KonsulinRolePatient, contextOwnRecipPath, true},
		{"researcher search is redacted", constvars.KonsulinRoleResearcher, []string{constvars.KonsulinRoleResearcher}, constvars.KonsulinRoleResearcher, contextResearchPath, false},
	}
	keep := ownership.RedactKeepFields(constvars.ResourceCommunication)

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			criteria := "the search returns 200 with entries | redacted Communication keeps only RedactKeep fields and drops status and note"
			if tt.full {
				criteria = "the search returns 200 with entries | own sender or recipient search keeps the full fields status and note"
			}
			harness.Scenario(t, tt.name, criteria)
			identity := testkit.Identity{UserID: tt.role + "-user", Roles: tt.roles, ActiveRole: tt.active}
			app := contextApp(t, contextBlaze(t), harness.WithIdentity(tt.role, identity))
			status, _, body := app.As(tt.role).Do(http.MethodGet, tt.path, nil)
			require.Equal(t, http.StatusOK, status, "GET %s must succeed, body: %v", tt.path, body)

			resources := contextCommunications(t, body)
			require.NotEmpty(t, resources, "the Communication search must return entries: %v", body)
			for _, resource := range resources {
				if tt.full {
					assert.Contains(t, resource, "status", "an own sender/recipient search must keep full fields")
					assert.Contains(t, resource, "note", "an own sender/recipient search must keep full fields")
					continue
				}
				for key := range resource {
					assert.Contains(t, keep, key, "a redacted Communication kept an unexpected field %q", key)
				}
				assert.NotContains(t, resource, "status", "a redacted Communication must drop status")
				assert.NotContains(t, resource, "note", "a redacted Communication must drop note")
			}
		})
	}
}

// TestFHIRContextDualIdentity asserts a user holding both Patient and
// Practitioner roles is evaluated with both identities: each active role can
// read the other identity's resources.
func TestFHIRContextDualIdentity(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"a user holding both Patient and Practitioner roles is evaluated with both identities so each active role can read the other identity's resources",
		"each resource returns 200 and decodes to an object | the resource is owned under one of the caller's identities")

	tests := []struct {
		name   string
		active string
		path   string
	}{
		{"active practitioner reads the patient identity's resource", constvars.KonsulinRolePractitioner, "/fhir/Appointment/" + contextAppointmentID},
		{"active patient reads the practitioner identity's resource", constvars.KonsulinRolePatient, "/fhir/Schedule/" + contextScheduleID},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, tt.name,
				"active role "+tt.active+" reads "+tt.path+" with 200 | the resource is owned under one of the caller's identities")
			identity := testkit.Identity{
				UserID:     "patient-user",
				Roles:      []string{constvars.KonsulinRolePatient, constvars.KonsulinRolePractitioner},
				ActiveRole: tt.active,
			}
			app := contextApp(t, contextBlaze(t), harness.WithIdentity(constvars.KonsulinRolePatient, identity))
			status, _, body := app.As(constvars.KonsulinRolePatient).Do(http.MethodGet, tt.path, nil)
			require.Equal(t, http.StatusOK, status,
				"dual-role %s must be evaluated with both identities, body: %v", tt.active, body)
			resource, ok := body.(map[string]any)
			require.True(t, ok, "the resource must decode to an object: %v", body)
			assert.Equal(t, contextTargetID(tt.path), resource["id"],
				"the resource must be owned under one of the caller's identities")
		})
	}
}

// contextApp boots the real stack with the recording ownership clients
// installed over the fake Blaze server.
func contextApp(t *testing.T, server *blazefake.Server, opt harness.Option) *harness.App {
	t.Helper()
	opts := []harness.Option{harness.WithBlaze(server)}
	if opt != nil {
		opts = append(opts, opt)
	}
	app := harness.NewApp(t, opts...)
	client := &contextLookupClient{baseURL: app.Blaze.URL() + "/fhir"}
	app.Middlewares.PatientFhirClient = client
	app.Middlewares.PractitionerFhirClient = client
	app.Middlewares.PractitionerRoleFhirClient = client
	return app
}

// contextBlaze seeds the Patient, Schedule, Appointment and Communications the
// context tests build on.
func contextBlaze(t *testing.T) *blazefake.Server {
	t.Helper()
	server := blazefake.NewStrict(t)
	server.Seed(map[string]any{"resourceType": constvars.ResourcePatient, "id": contextPatientID})
	server.Seed(map[string]any{
		"resourceType": constvars.ResourceSchedule, "id": contextScheduleID,
		"actor": []any{map[string]any{"reference": constvars.ResourcePractitioner + "/" + contextPractitionerID}},
	})
	server.Seed(map[string]any{
		"resourceType": constvars.ResourceAppointment, "id": contextAppointmentID, "status": "booked",
		"participant": []any{map[string]any{
			"actor": map[string]any{"reference": constvars.FHIRRefPrefixPatient + contextPatientID},
		}},
	})
	for _, communication := range contextCommunicationsSeed() {
		server.Seed(communication)
	}
	return server
}

// contextCommunicationsSeed builds one Communication per ownership shape plus
// an extra clinical note and status that redaction must drop.
func contextCommunicationsSeed() []map[string]any {
	communication := func(id, sender, recipient string) map[string]any {
		return map[string]any{
			"resourceType": constvars.ResourceCommunication, "id": id, "status": "completed",
			"note":      []any{map[string]any{"text": "clinical note"}},
			"topic":     map[string]any{"text": "research"},
			"sender":    map[string]any{"reference": sender},
			"recipient": []any{map[string]any{"reference": recipient}},
			"sent":      "2024-01-01T10:00:00Z",
		}
	}
	return []map[string]any{
		communication("comm-own-sender", "Patient/"+contextPatientID, "Patient/patient-2"),
		communication("comm-own-recipient", "Patient/patient-2", "Patient/"+contextPatientID),
		communication("comm-research", "Patient/patient-2", "Patient/patient-3"),
	}
}

// contextTargetID returns the final segment of an instance path.
func contextTargetID(path string) string {
	return path[strings.LastIndex(path, "/")+1:]
}

// contextQuery returns every recorded value of one query parameter for the
// fake Blaze requests of a resource type.
func contextQuery(t *testing.T, app *harness.App, resourceType, key string) []string {
	t.Helper()
	var values []string
	for _, recorded := range app.Blaze.Requests() {
		if recorded.Path == "/fhir/"+resourceType {
			values = append(values, recorded.Query[key]...)
		}
	}
	return values
}

// contextCommunications extracts the Communication resources from a single
// resource or a Bundle response.
func contextCommunications(t *testing.T, body any) []map[string]any {
	t.Helper()
	resource, ok := body.(map[string]any)
	require.True(t, ok, "response must decode to an object: %v", body)
	if resource["resourceType"] == constvars.ResourceBundle {
		entries, ok := resource["entry"].([]any)
		require.True(t, ok, "Bundle must carry entries: %v", resource)
		resources := make([]map[string]any, 0, len(entries))
		for _, raw := range entries {
			entry, ok := raw.(map[string]any)
			require.True(t, ok, "Bundle entry must decode to an object: %v", raw)
			item, ok := entry["resource"].(map[string]any)
			require.True(t, ok, "Bundle entry must carry a resource: %v", entry)
			resources = append(resources, item)
		}
		return resources
	}
	require.Equal(t, constvars.ResourceCommunication, resource["resourceType"], "expected a Communication response")
	return []map[string]any{resource}
}
