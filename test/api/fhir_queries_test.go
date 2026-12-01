package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/organizations"
	"github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/patients"
	practitionerRoles "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/practitioner_role"
	"github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/practitioners"
	"github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/questionnaire_responses"
	fhirResources "github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/resources"
	"github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/schedules"
	"github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/service_requests"
	"github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/slots"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const (
	fhirQueryScenarioEnv = "KONSULIN_TEST_FHIR_QUERY_SCENARIO"
	fhirQueryBasePath    = "/fhir/"
	fhirQueryIdentifier  = "https://konsulin.care/identifier"
)

// fhirSearchCase is one typed FHIR search executed against the strict fake.
type fhirSearchCase struct {
	name     string
	resource string
	search   func(context.Context) error
}

// TestFHIRQueries proves every fhir_spark search builder only sends search
// parameters the real Blaze declares. The typed clients are process-wide
// singletons, so the assertions run in a child process bound to a fresh strict
// fake Blaze, exactly like the privacy purge scenarios.
func TestFHIRQueries(t *testing.T) {
	if os.Getenv(fhirQueryScenarioEnv) == "1" {
		harness.Scenario(t,
			"every fhir_spark search builder only sends search parameters the real Blaze declares",
			"every typed search is accepted by the strict fake Blaze | each search reaches the fake exactly once as a GET | the strict fake rejects an undeclared search parameter")
		runFHIRQueryScenario(t)
		return
	}
	t.Parallel()
	harness.Scenario(t,
		"every fhir_spark search builder only sends search parameters the real Blaze declares",
		"the child process binds every typed client to a fresh strict fake Blaze | every typed search is accepted | the strict fake rejects an undeclared search parameter")
	cmd := exec.Command(os.Args[0], "-test.run=^TestFHIRQueries$")
	cmd.Env = append(os.Environ(), fhirQueryScenarioEnv+"=1")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "fhir query scenario failed:\n%s", out)
}

// runFHIRQueryScenario points every typed fhir_spark client at one strict fake
// Blaze, calls its search methods and asserts each request was accepted.
func runFHIRQueryScenario(t *testing.T) {
	t.Helper()
	blaze := blazefake.NewStrict(t)
	baseURL := blaze.URL() + fhirQueryBasePath
	logger := zap.NewNop()
	ctx := context.Background()
	active := true

	cases := []fhirSearchCase{
		{
			name:     "organization",
			resource: constvars.ResourceOrganization,
			search: func(ctx context.Context) error {
				_, _, err := organizations.NewOrganizationFhirClient(baseURL, logger).
					FindAll(ctx, "Klinik Sehat", "", 1, 10)
				return err
			},
		},
		{
			name:     "slot",
			resource: constvars.ResourceSlot,
			search: func(ctx context.Context) error {
				_, err := slots.NewSlotFhirClient(baseURL, logger).
					FindSlotsByScheduleWithQuery(ctx, "schedule-1", contracts.SlotSearchParams{
						Start:  "lt2026-01-01T00:00:00Z",
						Status: fhir_dto.SlotStatusFree,
					})
				return err
			},
		},
		{
			name:     "practitioner role",
			resource: constvars.ResourcePractitionerRole,
			search: func(ctx context.Context) error {
				_, err := practitionerRoles.NewPractitionerRoleFhirClient(baseURL, logger).
					Search(ctx, contracts.PractitionerRoleSearchParams{
						Active:         &active,
						PractitionerID: "practitioner-1",
						OrganizationID: "organization-1",
						Elements:       []string{"practitioner", "organization"},
					})
				return err
			},
		},
		{
			name:     "patient",
			resource: constvars.ResourcePatient,
			search: func(ctx context.Context) error {
				_, err := patients.NewPatientFhirClient(baseURL, logger).
					FindPatientByIdentifier(ctx, fhirQueryIdentifier+"|patient-1")
				return err
			},
		},
		{
			name:     "practitioner",
			resource: constvars.ResourcePractitioner,
			search: func(ctx context.Context) error {
				_, err := practitioners.NewPractitionerFhirClient(baseURL, logger).
					FindPractitionerByIdentifier(ctx, fhirQueryIdentifier, "practitioner-1")
				return err
			},
		},
		{
			name:     "schedule",
			resource: constvars.ResourceSchedule,
			search: func(ctx context.Context) error {
				_, err := schedules.NewScheduleFhirClient(baseURL, logger).
					Search(ctx, contracts.ScheduleSearchParams{ID: "schedule-1"})
				return err
			},
		},
		{
			name:     "questionnaire response",
			resource: constvars.ResourceQuestionnaireResponse,
			search: func(ctx context.Context) error {
				_, err := questionnaire_responses.NewQuestionnaireResponseFhirClient(baseURL, logger).
					FindQuestionnaireResponsesByIdentifier(ctx, fhirQueryIdentifier, "response-1")
				return err
			},
		},
		{
			name:     "service request",
			resource: constvars.ResourceServiceRequest,
			search: func(ctx context.Context) error {
				_, err := service_requests.NewServiceRequestFhirClient(baseURL, logger).
					Search(ctx, &fhir_dto.SearchServiceRequestInput{ID: "service-request-1"})
				return err
			},
		},
		{
			// Observation has no typed search method; its searches run through
			// the generic fhir_spark resources client.
			name:     "observation",
			resource: constvars.ResourceObservation,
			search: func(ctx context.Context) error {
				_, err := fhirResources.New(baseURL, logger).Search(ctx, constvars.ResourceObservation,
					url.Values{
						"patient": {"Patient/patient-1"},
						"code":    {"http://loinc.org|8867-4"},
					})
				return err
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			harness.Scenario(t, tc.name,
				"the "+tc.name+" search is accepted by the strict fake Blaze | it reaches the fake exactly once as GET /fhir/"+tc.resource)
			before := len(blaze.Requests())
			require.NoError(t, tc.search(ctx),
				"%s search must be accepted by the strict fake Blaze", tc.name)
			requests := blaze.Requests()
			require.Len(t, requests, before+1,
				"%s search must reach the fake exactly once", tc.name)
			last := requests[len(requests)-1]
			assert.Equal(t, http.MethodGet, last.Method)
			assert.Equal(t, "/fhir/"+tc.resource, last.Path)
		})
	}

	t.Run("undeclared parameter rejected", func(t *testing.T) {
		harness.Scenario(t, "undeclared parameter rejected",
			"the strict fake rejects a search parameter no CapabilityStatement declares | the response is 400 with an OperationOutcome")
		requireUndeclaredParamRejected(t, blaze)
	})
}

// requireUndeclaredParamRejected is the negative control: it proves the strict
// fake refuses a search parameter no CapabilityStatement declares, so the
// accepted searches above are meaningful.
func requireUndeclaredParamRejected(t *testing.T, blaze *blazefake.Server) {
	t.Helper()
	_, err := fhirResources.New(blaze.URL()+fhirQueryBasePath, zap.NewNop()).Search(
		context.Background(), constvars.ResourceObservation,
		url.Values{"definitely-undeclared": {"1"}},
	)
	require.Error(t, err, "the strict fake must reject an undeclared search parameter")

	resp, err := http.Get(blaze.URL() + "/fhir/Observation?definitely-undeclared=1")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)

	var outcome map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&outcome))
	assert.Equal(t, "OperationOutcome", outcome["resourceType"])
}
