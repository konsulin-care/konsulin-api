// Package blazefake provides an in-memory fake Blaze FHIR server for tests.
package blazefake

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"
)

const (
	basePath    = "/fhir"
	contentType = "application/fhir+json;charset=utf-8"

	fieldResourceType = "resourceType"
	fieldRelation     = "relation"
	fieldStatus       = "status"
)

// Recorded is a single request observed by the fake server.
type Recorded struct {
	Method string
	Path   string
	Query  url.Values
	Header http.Header
	Body   []byte
}

type failRule struct {
	path   string
	status int
	body   []byte
}

// Server is an httptest-backed fake Blaze server.
type Server struct {
	t          testing.TB
	httpServer *httptest.Server
	store      *Store

	mu       sync.Mutex
	requests []Recorded
	fails    []failRule
	delay    time.Duration
	encoding string
}

// New starts a fake Blaze server and closes it when the test ends.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{t: t, store: NewStore()}
	s.httpServer = httptest.NewServer(http.HandlerFunc(s.serveHTTP))
	t.Cleanup(s.httpServer.Close)
	return s
}

// URL returns the fake server base URL, without the /fhir base path.
func (s *Server) URL() string { return s.httpServer.URL }

// Seed stores a FHIR resource. Accepts raw JSON, []byte, string or any value
// that marshals to a JSON object.
func (s *Server) Seed(resource any) {
	s.t.Helper()
	data, err := decodeResource(resource)
	resourceType, _ := data["resourceType"].(string)
	if err != nil || resourceType == "" {
		s.t.Fatalf("blazefake: seed resource needs a JSON object with resourceType: %v", err)
	}
	id, _ := data["id"].(string)
	if id == "" {
		id = uuid.NewString()
	}
	s.store.put(resourceType, id, data)
}

// Requests returns a copy of the recorded requests in arrival order.
func (s *Server) Requests() []Recorded {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Recorded(nil), s.requests...)
}

// ResetRequests drops all recorded requests.
func (s *Server) ResetRequests() { s.mu.Lock(); s.requests = nil; s.mu.Unlock() }

// Fail makes requests matching path return status with outcome as the body.
func (s *Server) Fail(path string, status int, outcome any) {
	body, err := json.Marshal(outcome)
	if err != nil {
		s.t.Fatalf("blazefake: marshal fail outcome: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fails = append(s.fails, failRule{path: path, status: status, body: body})
}

// Delay makes every subsequent response wait for d before replying.
func (s *Server) Delay(d time.Duration) { s.mu.Lock(); s.delay = d; s.mu.Unlock() }

// SetEncoding compresses responses with "gzip", "br" or "zstd"; "" disables it.
func (s *Server) SetEncoding(encoding string) { s.mu.Lock(); s.encoding = encoding; s.mu.Unlock() }

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.requests = append(s.requests, Recorded{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Header: r.Header.Clone(), Body: body})
	delay, encoding := s.delay, s.encoding
	rule, hasRule := s.matchFail(r.URL.Path)
	s.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	if hasRule {
		s.writeJSON(w, encoding, rule.status, json.RawMessage(rule.body))
		return
	}
	s.route(w, r, body, encoding, splitPath(r.URL.Path))
}

func (s *Server) matchFail(path string) (failRule, bool) {
	trimmed := strings.TrimPrefix(path, basePath+"/")
	for i := len(s.fails) - 1; i >= 0; i-- {
		rule := s.fails[i]
		short := strings.TrimPrefix(rule.path, basePath+"/")
		if short == trimmed || rule.path == path || strings.HasSuffix(trimmed, short) {
			return rule, true
		}
	}
	return failRule{}, false
}

func splitPath(path string) []string {
	trimmed := strings.Trim(strings.TrimPrefix(path, basePath), "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

func (s *Server) route(w http.ResponseWriter, r *http.Request, body []byte, encoding string, seg []string) {
	switch {
	case len(seg) == 0 && r.Method == http.MethodGet:
		s.writeJSON(w, encoding, http.StatusOK, map[string]any{
			fieldResourceType: "CapabilityStatement", fieldStatus: "active", "kind": "instance", "fhirVersion": "4.0.1",
			"format": []string{"application/fhir+json"},
		})
	case len(seg) == 0 && r.Method == http.MethodPost:
		s.writeJSON(w, encoding, http.StatusOK, s.transactionResponse(body))
	case len(seg) == 1:
		s.handleType(w, r, body, encoding, seg[0])
	case len(seg) == 2:
		s.handleInstance(w, r, body, encoding, seg[0], seg[1])
	case len(seg) == 4 && seg[2] == "_history":
		s.handleVersion(w, r, encoding, seg[0], seg[1], seg[3])
	default:
		s.writeJSON(w, encoding, http.StatusNotFound, notFoundOutcome(""))
	}
}

func (s *Server) handleType(w http.ResponseWriter, r *http.Request, body []byte, encoding, resourceType string) {
	if !s.knownType(resourceType) {
		s.writeJSON(w, encoding, http.StatusNotFound, notFoundOutcome(""))
		return
	}
	if r.Method == http.MethodGet {
		s.writeJSON(w, encoding, http.StatusOK, s.searchBundle(resourceType, r.URL.Query()))
		return
	}
	data, err := decodeResource(body)
	if r.Method != http.MethodPost {
		s.writeJSON(w, encoding, http.StatusMethodNotAllowed, notFoundOutcome(""))
	} else if err != nil {
		s.writeJSON(w, encoding, http.StatusBadRequest, notFoundOutcome("Invalid resource."))
	} else {
		id, _ := data["id"].(string)
		s.writeCreate(w, encoding, resourceType, id, data)
	}
}

func (s *Server) handleInstance(w http.ResponseWriter, r *http.Request, body []byte, encoding, resourceType, id string) {
	if !s.knownType(resourceType) {
		s.writeJSON(w, encoding, http.StatusNotFound, notFoundOutcome(""))
		return
	}
	if r.Method == http.MethodGet {
		data, _, ok := s.store.get(resourceType, id)
		if !ok {
			s.writeJSON(w, encoding, http.StatusNotFound, notFoundOutcome(missingDiagnostics(resourceType, id)))
			return
		}
		s.writeJSON(w, encoding, http.StatusOK, data)
		return
	}
	if r.Method != http.MethodPut {
		s.writeJSON(w, encoding, http.StatusMethodNotAllowed, notFoundOutcome(""))
		return
	}
	data, err := decodeResource(body)
	if err != nil {
		s.writeJSON(w, encoding, http.StatusBadRequest, notFoundOutcome("Invalid resource."))
		return
	}
	s.writeCreate(w, encoding, resourceType, id, data)
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request, encoding, resourceType, id, version string) {
	data, current, ok := s.store.get(resourceType, id)
	if r.Method != http.MethodGet {
		s.writeJSON(w, encoding, http.StatusMethodNotAllowed, notFoundOutcome(""))
		return
	}
	if !ok || strconv.Itoa(current) != version {
		text := fmt.Sprintf("Resource `%s/%s` with version `%s` was not found.", resourceType, id, version)
		s.writeJSON(w, encoding, http.StatusNotFound, notFoundOutcome(text))
		return
	}
	s.writeJSON(w, encoding, http.StatusOK, data)
}

func (s *Server) writeCreate(w http.ResponseWriter, encoding, resourceType, id string, data map[string]any) {
	if id == "" {
		id = uuid.NewString()
	}
	stored, version := s.store.put(resourceType, id, data)
	w.Header().Set("Location", fmt.Sprintf("%s%s/%s/%s/_history/%d", s.URL(), basePath, resourceType, id, version))
	w.Header().Set("ETag", fmt.Sprintf(`W/"%d"`, version))
	s.writeJSON(w, encoding, http.StatusCreated, stored)
}

func (s *Server) knownType(resourceType string) bool {
	return knownResourceTypes[resourceType] || s.store.hasType(resourceType)
}

func (s *Server) writeJSON(w http.ResponseWriter, encoding string, status int, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, "marshal response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", contentType)
	var buf bytes.Buffer
	writer, err := compressor(encoding, &buf)
	if err == nil && writer != nil {
		_, err = writer.Write(body)
		if closeErr := writer.Close(); err == nil {
			err = closeErr
		}
	}
	if writer == nil || err != nil {
		w.WriteHeader(status)
		_, _ = w.Write(body)
		return
	}
	w.Header().Set("Content-Encoding", encoding)
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func compressor(encoding string, dest io.Writer) (io.WriteCloser, error) {
	switch encoding {
	case "":
		return nil, nil
	case "gzip":
		return gzip.NewWriter(dest), nil
	case "br":
		return brotli.NewWriter(dest), nil
	case "zstd":
		return zstd.NewWriter(dest)
	}
	return nil, fmt.Errorf("unsupported encoding %q", encoding)
}

// knownResourceTypes lists the FHIR R4 resource types Blaze exposes.
var knownResourceTypes = func() map[string]bool {
	set := map[string]bool{}
	for _, name := range strings.Fields("Patient Group Observation Condition Medication Procedure Encounter AllergyIntolerance Immunization Appointment CarePlan ChargeItemDefinition DiagnosticReport PractitionerRole Practitioner Schedule Slot Organization Questionnaire QuestionnaireResponse ResearchStudy ResearchSubject Consent Device Location HealthcareService ServiceRequest Invoice PaymentReconciliation PaymentNotice MedicationRequest MedicationAdministration Communication PlanDefinition Bundle") {
		set[name] = true
	}
	return set
}()
