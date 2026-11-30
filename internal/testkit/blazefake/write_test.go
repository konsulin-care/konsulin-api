package blazefake_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// send issues one request against the fake and returns the response and body.
func send(t *testing.T, method, url, body string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/fhir+json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp, raw
}

// firstIssue decodes an OperationOutcome body and returns its first issue.
func firstIssue(t *testing.T, body []byte) map[string]any {
	t.Helper()
	outcome := decode(t, body)
	require.Equal(t, "OperationOutcome", outcome["resourceType"])
	issues, ok := outcome["issue"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, issues)
	issue, ok := issues[0].(map[string]any)
	require.True(t, ok)
	return issue
}

func TestPutWithoutIDIsRejected(t *testing.T) {
	t.Parallel()
	fake := blazefake.New(t)

	resp, body := send(t, http.MethodPut, fake.URL()+"/fhir/Patient/p1",
		`{"resourceType":"Patient","active":true}`)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)

	issue := firstIssue(t, body)
	assert.Equal(t, "required", issue["code"])
	diagnostics, _ := issue["diagnostics"].(string)
	assert.NotEmpty(t, diagnostics)

	after, _ := get(t, fake.URL()+"/fhir/Patient/p1")
	assert.Equal(t, http.StatusNotFound, after.StatusCode, "rejected update must store nothing")
}

func TestPutIDMismatchIsRejected(t *testing.T) {
	t.Parallel()
	fake := blazefake.New(t)

	resp, body := send(t, http.MethodPut, fake.URL()+"/fhir/Patient/p1",
		`{"resourceType":"Patient","id":"p2","active":true}`)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Equal(t, "invariant", firstIssue(t, body)["code"])

	resp, _ = send(t, http.MethodPut, fake.URL()+"/fhir/Patient/p1",
		`{"resourceType":"Patient","id":"p1","active":true}`)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	assert.Equal(t, fake.URL()+"/fhir/Patient/p1/_history/1", resp.Header.Get("Location"))
	assert.Equal(t, `W/"1"`, resp.Header.Get("ETag"))
}

func TestDeleteIsIdempotent(t *testing.T) {
	t.Parallel()
	fake := blazefake.New(t)
	fake.Seed(map[string]any{"resourceType": "Patient", "id": "p1"})

	resp, body := send(t, http.MethodDelete, fake.URL()+"/fhir/Patient/p1", "")
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	assert.Empty(t, body)
	assert.Equal(t, `W/"2"`, resp.Header.Get("ETag"))

	after, _ := get(t, fake.URL()+"/fhir/Patient/p1")
	require.Equal(t, http.StatusNotFound, after.StatusCode, "deleted resource must be gone")

	resp, _ = send(t, http.MethodDelete, fake.URL()+"/fhir/Patient/p2", "")
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	assert.Equal(t, `W/"1"`, resp.Header.Get("ETag"))
}
