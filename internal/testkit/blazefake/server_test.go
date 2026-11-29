package blazefake_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func decode(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(body, &out))
	return out
}

func get(t *testing.T, url string) (*http.Response, []byte) {
	t.Helper()
	resp, err := http.Get(url)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp, body
}

func TestMissingReadReturnsOperationOutcome(t *testing.T) {
	t.Parallel()
	fake := blazefake.New(t)
	fake.Seed(map[string]any{"resourceType": "Patient", "id": "known"})

	resp, body := get(t, fake.URL()+"/fhir/Patient/missing")
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	assert.Equal(t, "application/fhir+json;charset=utf-8", resp.Header.Get("Content-Type"))

	outcome := decode(t, body)
	assert.Equal(t, "OperationOutcome", outcome["resourceType"])
	issues, ok := outcome["issue"].([]any)
	require.True(t, ok)
	require.Len(t, issues, 1)
	issue := issues[0].(map[string]any)
	assert.Equal(t, "error", issue["severity"])
	assert.Equal(t, "not-found", issue["code"])
	assert.Equal(t, "Resource `Patient/missing` was not found.", issue["diagnostics"])
}

func TestUnknownResourceTypeHasNoDiagnostics(t *testing.T) {
	t.Parallel()
	fake := blazefake.New(t)

	resp, body := get(t, fake.URL()+"/fhir/Foo/x")
	require.Equal(t, http.StatusNotFound, resp.StatusCode)

	outcome := decode(t, body)
	assert.Equal(t, "OperationOutcome", outcome["resourceType"])
	issues := outcome["issue"].([]any)
	require.Len(t, issues, 1)
	issue := issues[0].(map[string]any)
	assert.Equal(t, "not-found", issue["code"])
	_, hasDiagnostics := issue["diagnostics"]
	assert.False(t, hasDiagnostics, "unknown type must not carry diagnostics")
}

func TestRequestsAreRecordedAndReset(t *testing.T) {
	t.Parallel()
	fake := blazefake.New(t)
	fake.Seed(map[string]any{"resourceType": "Patient", "id": "p1"})

	req, err := http.NewRequest(http.MethodPut, fake.URL()+"/fhir/Patient/p1?foo=bar&x=1", nil)
	require.NoError(t, err)
	req.Header.Set("X-Probe", "yes")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()

	req2, err := http.NewRequest(http.MethodPost, fake.URL()+"/fhir/Patient", nil)
	require.NoError(t, err)
	req2.Header.Set("Content-Type", "application/fhir+json")
	resp2, err := http.DefaultClient.Do(req2)
	require.NoError(t, err)
	_ = resp2.Body.Close()

	records := fake.Requests()
	require.Len(t, records, 2)
	assert.Equal(t, http.MethodPut, records[0].Method)
	assert.Equal(t, "/fhir/Patient/p1", records[0].Path)
	assert.Equal(t, "bar", records[0].Query.Get("foo"))
	assert.Equal(t, "yes", records[0].Header.Get("X-Probe"))

	fake.ResetRequests()
	assert.Empty(t, fake.Requests())
}

func TestRequestRecordingCapturesBody(t *testing.T) {
	t.Parallel()
	fake := blazefake.New(t)
	payload := `{"resourceType":"Patient","id":"new"}`
	resp, err := http.Post(fake.URL()+"/fhir/Patient", "application/fhir+json",
		io.NopCloser(strings.NewReader(payload)))
	require.NoError(t, err)
	_ = resp.Body.Close()

	records := fake.Requests()
	require.Len(t, records, 1)
	assert.JSONEq(t, payload, string(records[0].Body))
}

func TestSearchBundle(t *testing.T) {
	t.Parallel()
	fake := blazefake.New(t)
	fake.Seed(map[string]any{"resourceType": "Patient", "id": "p1", "name": "Alice"})
	fake.Seed(map[string]any{"resourceType": "Patient", "id": "p2", "name": "Bob"})
	fake.Seed(map[string]any{"resourceType": "Observation", "id": "o1"})

	resp, body := get(t, fake.URL()+"/fhir/Patient")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	bundle := decode(t, body)
	assert.Equal(t, "Bundle", bundle["resourceType"])
	assert.Equal(t, "searchset", bundle["type"])
	assert.Equal(t, float64(2), bundle["total"])

	links := bundle["link"].([]any)
	require.NotEmpty(t, links)
	self := links[0].(map[string]any)
	assert.Equal(t, "self", self["relation"])

	entries := bundle["entry"].([]any)
	require.Len(t, entries, 2)
	entry := entries[0].(map[string]any)
	assert.Contains(t, entry["fullUrl"], "/fhir/Patient/")
	assert.Equal(t, "match", entry["search"].(map[string]any)["mode"])
	assert.Equal(t, "Patient", entry["resource"].(map[string]any)["resourceType"])
}

func TestSearchFiltersResults(t *testing.T) {
	t.Parallel()
	fake := blazefake.New(t)
	fake.Seed(map[string]any{"resourceType": "Patient", "id": "p1", "name": "Alice"})
	fake.Seed(map[string]any{"resourceType": "Patient", "id": "p2", "name": "Bob"})

	_, body := get(t, fake.URL()+"/fhir/Patient?_id=p2")
	bundle := decode(t, body)
	assert.Equal(t, float64(1), bundle["total"])
	entries := bundle["entry"].([]any)
	require.Len(t, entries, 1)
	resource := entries[0].(map[string]any)["resource"].(map[string]any)
	assert.Equal(t, "p2", resource["id"])
}

func TestSearchSortOmitsTotal(t *testing.T) {
	t.Parallel()
	fake := blazefake.New(t)
	fake.Seed(map[string]any{"resourceType": "Patient", "id": "p1"})

	_, body := get(t, fake.URL()+"/fhir/Patient?_sort=name")
	bundle := decode(t, body)
	_, hasTotal := bundle["total"]
	assert.False(t, hasTotal, "_sort search must not carry total")
	assert.Contains(t, bundle, "entry")
}

func TestSearchSummaryCount(t *testing.T) {
	t.Parallel()
	fake := blazefake.New(t)
	fake.Seed(map[string]any{"resourceType": "Patient", "id": "p1"})
	fake.Seed(map[string]any{"resourceType": "Patient", "id": "p2"})

	_, body := get(t, fake.URL()+"/fhir/Patient?_summary=count")
	bundle := decode(t, body)
	assert.Equal(t, float64(2), bundle["total"])
	_, hasEntry := bundle["entry"]
	assert.False(t, hasEntry, "_summary=count must not carry entries")
}

func TestSearchCountAddsPagingLinks(t *testing.T) {
	t.Parallel()
	fake := blazefake.New(t)
	for i := 0; i < 3; i++ {
		fake.Seed(map[string]any{"resourceType": "Patient", "id": fmt.Sprintf("p%d", i)})
	}

	_, body := get(t, fake.URL()+"/fhir/Patient?_count=2")
	bundle := decode(t, body)
	assert.Equal(t, float64(3), bundle["total"])
	entries := bundle["entry"].([]any)
	require.Len(t, entries, 2)
	relations := map[string]bool{}
	for _, l := range bundle["link"].([]any) {
		relations[l.(map[string]any)["relation"].(string)] = true
	}
	assert.True(t, relations["self"])
	assert.True(t, relations["first"])
	assert.True(t, relations["next"])
}

func TestCreateReturnsLocationAndETag(t *testing.T) {
	t.Parallel()
	fake := blazefake.New(t)

	resp, err := http.Post(fake.URL()+"/fhir/Patient", "application/fhir+json",
		jsonReader(map[string]any{"resourceType": "Patient", "id": "p1", "name": "Alice"}))
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	assert.Equal(t, fake.URL()+"/fhir/Patient/p1/_history/1", resp.Header.Get("Location"))
	assert.Equal(t, `W/"1"`, resp.Header.Get("ETag"))
}

func TestFailHookOverridesResponse(t *testing.T) {
	t.Parallel()
	fake := blazefake.New(t)
	fake.Seed(map[string]any{"resourceType": "Patient", "id": "p1"})
	fake.Fail("Patient/p1", http.StatusServiceUnavailable, map[string]any{
		"resourceType": "OperationOutcome",
		"issue":        []any{map[string]any{"severity": "error", "code": "exception", "diagnostics": "upstream down"}},
	})

	resp, body := get(t, fake.URL()+"/fhir/Patient/p1")
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	outcome := decode(t, body)
	assert.Equal(t, "upstream down", outcome["issue"].([]any)[0].(map[string]any)["diagnostics"])
}

func TestDelayHook(t *testing.T) {
	t.Parallel()
	fake := blazefake.New(t)
	fake.Delay(30 * time.Millisecond)

	start := time.Now()
	_, _ = get(t, fake.URL()+"/fhir/metadata")
	assert.GreaterOrEqual(t, time.Since(start), 30*time.Millisecond)
}

func jsonReader(v any) io.Reader {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return &readCloser{data: data}
}

type readCloser struct {
	data []byte
	pos  int
}

func (r *readCloser) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	return n, nil
}

func (r *readCloser) Close() error { return nil }
