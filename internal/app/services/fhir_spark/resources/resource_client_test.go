package resources

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// fhirStore is an in-memory FHIR-like store backing the round-trip tests.
type fhirStore struct {
	t    *testing.T
	mu   sync.Mutex
	data map[string][]byte
}

// newFHIRStore serves an in-memory FHIR-like store backing the round-trip
// tests: POST creates with a synthetic id, GET reads, PUT overwrites, and
// GET on the type path returns a searchset bundle of stored entries.
func newFHIRStore(t *testing.T) *httptest.Server {
	t.Helper()
	store := &fhirStore{t: t, data: map[string][]byte{}}
	return httptest.NewServer(http.HandlerFunc(store.serve))
}

// serve dispatches one FHIR store request by HTTP method.
func (s *fhirStore) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/fhir+json")

	path := strings.TrimPrefix(r.URL.Path, "/")
	parts := strings.SplitN(path, "/", 2)

	switch r.Method {
	case http.MethodPost:
		s.handlePost(w, r, parts)
	case http.MethodGet:
		s.handleGet(w, parts)
	case http.MethodPut:
		s.handlePut(w, r, parts)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// handlePost creates a resource with a synthetic id when none is supplied.
func (s *fhirStore) handlePost(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) != 1 {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body := readBody(s.t, r)
	var res struct {
		ID string `json:"id"`
	}
	require.NoError(s.t, json.Unmarshal(body, &res))
	if res.ID == "" {
		res.ID = strings.ToLower(parts[0]) + "-1"
		var m map[string]any
		require.NoError(s.t, json.Unmarshal(body, &m))
		m["id"] = res.ID
		body, _ = json.Marshal(m)
	}
	s.data[parts[0]+"/"+res.ID] = body
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(body)
}

// handleGet reads a resource by id or returns a searchset bundle for a type.
func (s *fhirStore) handleGet(w http.ResponseWriter, parts []string) {
	switch len(parts) {
	case 2:
		stored, ok := s.data[parts[0]+"/"+parts[1]]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"resourceType":"OperationOutcome","issue":[{"severity":"error","diagnostics":"not found"}]}`))
			return
		}
		_, _ = w.Write(stored)
	case 1:
		s.writeSearchBundle(w, parts[0])
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// writeSearchBundle writes all stored entries for a resource type as a bundle.
func (s *fhirStore) writeSearchBundle(w http.ResponseWriter, resourceType string) {
	entries := make([]map[string]json.RawMessage, 0)
	for key, stored := range s.data {
		if strings.HasPrefix(key, resourceType+"/") {
			entries = append(entries, map[string]json.RawMessage{"resource": stored})
		}
	}
	bundle := map[string]any{
		"resourceType": "Bundle",
		"type":         "searchset",
		"total":        len(entries),
		"entry":        entries,
	}
	_ = json.NewEncoder(w).Encode(bundle)
}

// handlePut overwrites a stored resource by type and id.
func (s *fhirStore) handlePut(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) != 2 {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body := readBody(s.t, r)
	s.data[parts[0]+"/"+parts[1]] = body
	_, _ = w.Write(body)
}

func readBody(t *testing.T, r *http.Request) []byte {
	t.Helper()
	body := make([]byte, 0)
	buf := make([]byte, 4096)
	for {
		n, err := r.Body.Read(buf)
		body = append(body, buf[:n]...)
		if err != nil {
			break
		}
	}
	return body
}

// TestResourceClient_RoundTrip covers Create, Read, Update and Search
// round-tripping raw resources for every resource type this client serves.
func TestResourceClient_RoundTrip(t *testing.T) {
	server := newFHIRStore(t)
	defer server.Close()

	client := New(server.URL, zap.NewNop())
	ctx := context.Background()

	resourceTypes := []string{"Task", "Endpoint", "Consent", "ResearchSubject", "ResearchStudy"}
	for _, resourceType := range resourceTypes {
		t.Run(resourceType, func(t *testing.T) {
			createBody := json.RawMessage(fmt.Sprintf(`{"resourceType":%q,"status":"active"}`, resourceType))

			created, err := client.Create(ctx, resourceType, createBody)
			require.NoError(t, err)
			var createdRes struct {
				ResourceType string `json:"resourceType"`
				ID           string `json:"id"`
			}
			require.NoError(t, json.Unmarshal(created, &createdRes))
			assert.Equal(t, resourceType, createdRes.ResourceType)
			assert.NotEmpty(t, createdRes.ID)

			read, err := client.Read(ctx, resourceType, createdRes.ID)
			require.NoError(t, err)
			assert.JSONEq(t, string(created), string(read))

			updateBody := json.RawMessage(fmt.Sprintf(
				`{"resourceType":%q,"id":%q,"status":"completed"}`, resourceType, createdRes.ID))
			updated, err := client.Update(ctx, resourceType, createdRes.ID, updateBody)
			require.NoError(t, err)
			assert.JSONEq(t, string(updateBody), string(updated))

			readBack, err := client.Read(ctx, resourceType, createdRes.ID)
			require.NoError(t, err)
			assert.JSONEq(t, string(updateBody), string(readBack))

			found, err := client.Search(ctx, resourceType, url.Values{"status": {"completed"}})
			require.NoError(t, err)
			require.Len(t, found, 1)
			assert.JSONEq(t, string(updateBody), string(found[0]))
		})
	}
}

// TestResourceClient_Non2xx_ReturnsMappedError asserts a non-2xx FHIR
// response surfaces as a mapped exceptions.CustomError, not a raw error.
func TestResourceClient_Non2xx_ReturnsMappedError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/fhir+json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(
			`{"resourceType":"OperationOutcome","issue":[{"severity":"error","diagnostics":"blaze down"}]}`))
	}))
	defer server.Close()

	client := New(server.URL, zap.NewNop())
	ctx := context.Background()

	cases := []struct {
		name string
		call func() error
	}{
		{"Create", func() error {
			_, err := client.Create(ctx, "Task", json.RawMessage(`{"resourceType":"Task"}`))
			return err
		}},
		{"Read", func() error {
			_, err := client.Read(ctx, "Task", "task-1")
			return err
		}},
		{"Update", func() error {
			_, err := client.Update(ctx, "Task", "task-1", json.RawMessage(`{"resourceType":"Task"}`))
			return err
		}},
		{"Search", func() error {
			_, err := client.Search(ctx, "Task", url.Values{"status": {"requested"}})
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			require.Error(t, err)
			var customErr *exceptions.CustomError
			require.ErrorAs(t, err, &customErr)
			assert.Contains(t, customErr.DevMessage, "status 503")
			assert.Contains(t, customErr.DevMessage, "blaze down")
		})
	}
}
