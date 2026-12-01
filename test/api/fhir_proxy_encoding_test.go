package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// encodingDisallowedResource is a known FHIR type no role may GET.
	encodingDisallowedResource = "Device"
	// encodingAllowedResource is a FHIR type Superadmin may GET.
	encodingAllowedResource = "Organization"
	// encodingCommunicationResource keeps the response mutated after RBAC
	// filtering: Superadmin Communication reads are redacted, which makes the
	// bridge re-encode the filtered body instead of forwarding the upstream one.
	encodingCommunicationResource = "Communication"
	// encodingUnknown is a content encoding the proxy must reject.
	encodingUnknown = "lz4"
)

// TestFHIRProxyResponseEncodings asserts an upstream body compressed with
// gzip, br or zstd is decoded for filtering and re-encoded on the way out. The
// Superadmin Bundle used here also proves the RBAC filter runs on the decoded
// body: entries whose resource type no role may GET are dropped.
func TestFHIRProxyResponseEncodings(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"an upstream body compressed with gzip, br or zstd is decoded for filtering and re-encoded on the way out, proving the RBAC filter runs on the decoded body",
		"the proxied response returns 200 and keeps the upstream content encoding | the FHIR media type is preserved | RBAC drops the disallowed entry and keeps GET-allowed entries")

	for _, encoding := range []string{"gzip", "br", "zstd"} {
		encoding := encoding
		t.Run(encoding, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, encoding,
				"the "+encoding+" response returns 200 and keeps the "+encoding+" content encoding | the FHIR media type is preserved | RBAC drops the disallowed entry and keeps GET-allowed entries")
			app := harness.NewApp(t, harness.WithIdentity(constvars.KonsulinRoleSuperadmin, testkit.Identity{
				UserID:     "superadmin-user",
				Roles:      []string{constvars.KonsulinRoleSuperadmin},
				ActiveRole: constvars.KonsulinRoleSuperadmin,
			}))
			app.Blaze.SetEncoding(encoding)
			app.Blaze.Fail("Questionnaire", http.StatusOK, encodingBundle())

			status, header, raw := app.As(constvars.KonsulinRoleSuperadmin).
				WithHeader("Accept-Encoding", encoding).
				DoRaw(http.MethodGet, proxyQuestionnairePath, nil)
			require.Equal(t, http.StatusOK, status, "proxied response must succeed, body: %s", raw)
			assert.Equal(t, encoding, header.Get(constvars.HeaderContentEncoding),
				"bridge must preserve the upstream content encoding")
			assert.Contains(t, header.Get("Content-Type"), proxyFHIRMIME,
				"bridge must preserve the FHIR media type")

			decoded := decodeResponseBody(t, encoding, raw)
			types := bundleResourceTypes(t, decoded)
			assert.ElementsMatch(t, []string{encodingAllowedResource, encodingCommunicationResource}, types,
				"RBAC must drop the disallowed entry and keep GET-allowed entries: %s", decoded)
			assert.NotContains(t, types, encodingDisallowedResource,
				"entries whose resource type no role may GET must be dropped: %s", decoded)
		})
	}
}

// TestFHIRProxyResponseFailClosed asserts the proxy fails closed (500 error
// envelope, no upstream body leaked) when the upstream content encoding is
// unknown or the compressed body cannot be decoded.
func TestFHIRProxyResponseFailClosed(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"the proxy fails closed with a 500 error envelope and no upstream body leak when the content encoding is unknown or the compressed body cannot be decoded",
		"the request returns 500 | the response is the standard error envelope")

	tests := []struct {
		name     string
		encoding string
		body     []byte
	}{
		{
			name:     "unknown content encoding",
			encoding: encodingUnknown,
			body:     []byte(`{"resourceType":"OperationOutcome"}`),
		},
		{
			name:     "undecodable gzip body",
			encoding: "gzip",
			body:     []byte("this is not a gzip stream"),
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, tt.name,
				"the "+tt.encoding+" response fails closed with 500 and an error envelope")
			app := harness.NewApp(t)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set(constvars.HeaderContentEncoding, tt.encoding)
				w.Header().Set("Content-Type", proxyFHIRMIME)
				_, _ = w.Write(tt.body)
			}))
			t.Cleanup(upstream.Close)

			status, _, body := serveBridgeTarget(t, app, upstream.URL+"/fhir",
				http.MethodGet, proxyQuestionnairePath, tt.encoding)
			require.Equal(t, http.StatusInternalServerError, status,
				"%s must fail closed, body: %s", tt.name, body)
			assertErrorEnvelope(t, status, body)
		})
	}
}

// encodingBundle builds a Superadmin-readable search Bundle holding GET-allowed
// entries and one resource type no RBAC policy allows for GET.
// Returns: the Bundle payload to serve as the upstream response.
func encodingBundle() map[string]any {
	return map[string]any{
		"resourceType": constvars.ResourceBundle,
		"type":         "searchset",
		"entry": []any{
			map[string]any{
				"resource": map[string]any{
					"resourceType": encodingAllowedResource,
					"id":           "org-1",
				},
			},
			map[string]any{
				"resource": map[string]any{
					"resourceType": encodingDisallowedResource,
					"id":           "device-1",
				},
			},
			map[string]any{
				"resource": map[string]any{
					"resourceType": encodingCommunicationResource,
					"id":           "communication-1",
				},
			},
		},
	}
}

// bundleResourceTypes decodes a FHIR Bundle body and returns its entry resource
// types in order.
// Parameters: t is the owning test, raw is the decoded Bundle JSON.
// Returns: the resource type of every entry.
func bundleResourceTypes(t *testing.T, raw []byte) []string {
	t.Helper()
	var bundle struct {
		ResourceType string `json:"resourceType"`
		Entry        []struct {
			Resource struct {
				ResourceType string `json:"resourceType"`
			} `json:"resource"`
		} `json:"entry"`
	}
	require.NoError(t, json.Unmarshal(raw, &bundle),
		"filtered response must be a JSON Bundle: %s", raw)
	require.Equal(t, constvars.ResourceBundle, bundle.ResourceType,
		"filtered response must stay a Bundle: %s", raw)
	types := make([]string, 0, len(bundle.Entry))
	for _, entry := range bundle.Entry {
		types = append(types, entry.Resource.ResourceType)
	}
	return types
}

// decodeResponseBody decompresses a proxied response body with the named
// content encoding.
// Parameters: t is the owning test, encoding is "gzip", "br" or "zstd", raw is
// the encoded response body.
// Returns: the decoded body.
func decodeResponseBody(t *testing.T, encoding string, raw []byte) []byte {
	t.Helper()
	switch encoding {
	case "gzip":
		reader, err := gzip.NewReader(bytes.NewReader(raw))
		require.NoError(t, err, "response must carry a valid gzip body")
		defer func() { _ = reader.Close() }()
		decoded, err := io.ReadAll(reader)
		require.NoError(t, err)
		return decoded
	case "br":
		decoded, err := io.ReadAll(brotli.NewReader(bytes.NewReader(raw)))
		require.NoError(t, err, "response must carry a valid brotli body")
		return decoded
	case "zstd":
		reader, err := zstd.NewReader(bytes.NewReader(raw))
		require.NoError(t, err, "response must carry a valid zstd body")
		defer reader.Close()
		decoded, err := io.ReadAll(reader)
		require.NoError(t, err)
		return decoded
	default:
		t.Fatalf("decodeResponseBody: unsupported encoding %q", encoding)
		return nil
	}
}

// serveBridgeTarget serves one request through the real bridge handler against
// an explicit upstream target and decodes the response body as JSON.
// Parameters: t is the owning test, app the harness app, target the upstream
// base URL including /fhir, method and path the request target, acceptEncoding
// the request's Accept-Encoding header.
// Returns: the status code, response headers and decoded body.
func serveBridgeTarget(
	t *testing.T,
	app *harness.App,
	target, method, path, acceptEncoding string,
) (int, http.Header, any) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Accept-Encoding", acceptEncoding)
	req = req.WithContext(context.WithValue(req.Context(), constvars.CONTEXT_RAW_BODY, []byte{}))
	recorder := httptest.NewRecorder()
	app.Middlewares.Bridge(target).ServeHTTP(recorder, req)

	var decoded any
	if raw := recorder.Body.Bytes(); len(raw) > 0 {
		require.NoError(t, json.Unmarshal(raw, &decoded), "response body must be JSON: %s", raw)
	}
	return recorder.Code, recorder.Header(), decoded
}
