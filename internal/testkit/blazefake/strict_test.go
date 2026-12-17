package blazefake_test

import (
	"net/http"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// requireInvalid asserts a 400 OperationOutcome carrying code invalid.
func requireInvalid(t *testing.T, resp *http.Response, body []byte) {
	t.Helper()
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	outcome := decode(t, body)
	require.Equal(t, "OperationOutcome", outcome["resourceType"])
	issues, ok := outcome["issue"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, issues)
	issue := issues[0].(map[string]any)
	assert.Equal(t, "error", issue["severity"])
	assert.Equal(t, "invalid", issue["code"])
	assert.NotEmpty(t, issue["diagnostics"])
}

func TestStrictRejectsUndeclaredSearchParam(t *testing.T) {
	t.Parallel()
	fake := blazefake.NewStrict(t)
	fake.Seed(map[string]any{"resourceType": "Patient", "id": "p1", "name": "Alice"})

	resp, body := get(t, fake.URL()+"/fhir/Patient?nickname=Al")
	requireInvalid(t, resp, body)
}

func TestStrictRejectsUndeclaredParamPerResourceType(t *testing.T) {
	t.Parallel()
	fake := blazefake.NewStrict(t)

	// "email" is declared for Patient but not for Slot.
	resp, body := get(t, fake.URL()+"/fhir/Slot?email=a@example.com")
	requireInvalid(t, resp, body)
}

func TestStrictAcceptsDeclaredParamAndModifiers(t *testing.T) {
	t.Parallel()
	fake := blazefake.NewStrict(t)
	fake.Seed(map[string]any{"resourceType": "Patient", "id": "p1", "name": "Alice"})

	for _, query := range []string{
		"?name=Alice",
		"?name:contains=lic",
		"?name:exact=Alice",
		"?birthdate=ge1990-01-01",
	} {
		resp, body := get(t, fake.URL()+"/fhir/Patient"+query)
		require.Equal(t, http.StatusOK, resp.StatusCode, "query %s must be accepted", query)
		assert.Equal(t, "Bundle", decode(t, body)["resourceType"])
	}
}

func TestStrictAcceptsDeclaredParamsOnOtherTypes(t *testing.T) {
	t.Parallel()
	fake := blazefake.NewStrict(t)
	fake.Seed(map[string]any{"resourceType": "Slot", "id": "s1"})
	fake.Seed(map[string]any{"resourceType": "Practitioner", "id": "pr1"})
	fake.Seed(map[string]any{"resourceType": "Organization", "id": "o1"})

	for _, path := range []string{
		"/fhir/Slot?schedule=Schedule/sch-1&start=ge2025-01-01&status=free",
		"/fhir/Slot?schedule.actor=PractitionerRole/r1",
		"/fhir/Practitioner?name:contains=ali",
		"/fhir/Organization?name:contains=Clinic",
	} {
		resp, body := get(t, fake.URL()+path)
		require.Equal(t, http.StatusOK, resp.StatusCode, "path %s must be accepted: %s", path, body)
	}
}

func TestStrictAcceptsResultParameters(t *testing.T) {
	t.Parallel()
	fake := blazefake.NewStrict(t)
	fake.Seed(map[string]any{"resourceType": "Patient", "id": "p1", "name": "Alice"})

	for _, query := range []string{
		"?_sort=-_lastUpdated",
		"?_count=2",
		"?_elements=name",
		"?_summary=count",
		"?_include=Patient:general-practitioner",
		"?_revinclude=Provenance:target",
		"?_total=accurate",
		"?_format=application/fhir+json",
		"?_id=p1",
	} {
		resp, body := get(t, fake.URL()+"/fhir/Patient"+query)
		require.Equal(t, http.StatusOK, resp.StatusCode, "query %s must be accepted: %s", query, body)
	}
}

func TestStrictRejectsPathStyleSearch(t *testing.T) {
	t.Parallel()
	fake := blazefake.NewStrict(t)

	for _, path := range []string{
		"/fhir/Slot/schedule=Schedule/sch-1",
		"/fhir/Patient/name=Alice",
	} {
		resp, body := get(t, fake.URL()+path)
		requireInvalid(t, resp, body)
	}
}

func TestStrictRejectsMalformedQuery(t *testing.T) {
	t.Parallel()
	fake := blazefake.NewStrict(t)

	for _, path := range []string{
		"/fhir/Organization?name:contains=Clinic&?page=1&?_count=10",
		"/fhir/Patient?&_count=1",
		"/fhir/Patient??_count=1",
	} {
		resp, body := get(t, fake.URL()+path)
		requireInvalid(t, resp, body)
	}
}

func TestStrictRejectsInvalidResultParamValue(t *testing.T) {
	t.Parallel()
	fake := blazefake.NewStrict(t)

	resp, body := get(t, fake.URL()+"/fhir/Patient?_count=abc")
	requireInvalid(t, resp, body)
}

func TestLenientIgnoresUndeclaredSearchParam(t *testing.T) {
	t.Parallel()
	fake := blazefake.NewStrict(t, blazefake.WithLenient())
	fake.Seed(map[string]any{"resourceType": "Patient", "id": "p1"})

	for _, query := range []string{"?nickname=Al", "?_count=abc", "?&_count=1"} {
		resp, body := get(t, fake.URL()+"/fhir/Patient"+query)
		require.Equal(t, http.StatusOK, resp.StatusCode, "query %s must be accepted when lenient: %s", query, body)
	}

	resp, _ := get(t, fake.URL()+"/fhir/Slot/schedule=Schedule/sch-1")
	assert.Equal(t, http.StatusNotFound, resp.StatusCode, "lenient mode keeps the base routing")
}

func TestWithLenientMethodDisablesStrictMode(t *testing.T) {
	t.Parallel()
	fake := blazefake.NewStrict(t).WithLenient()
	fake.Seed(map[string]any{"resourceType": "Patient", "id": "p1"})

	resp, _ := get(t, fake.URL()+"/fhir/Patient?nickname=Al")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestNewStrictDefaultsToStrictValidation(t *testing.T) {
	t.Parallel()
	fake := blazefake.NewStrict(t)

	resp, _ := get(t, fake.URL()+"/fhir/Patient?nickname=Al")
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
}
