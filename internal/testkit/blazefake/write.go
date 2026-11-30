package blazefake

import (
	"fmt"
	"net/http"
)

// OperationOutcome field names shared by the write helpers.
const (
	outcomeType      = "OperationOutcome"
	fieldIssue       = "issue"
	fieldSeverity    = "severity"
	fieldCode        = "code"
	fieldDiagnostics = "diagnostics"
	severityError    = "error"
)

// handlePut applies an instance-level update. FHIR R4 requires the body id to
// be present and identical to the id in the URL, so both mismatches answer 400.
func (s *Server) handlePut(w http.ResponseWriter, body []byte, encoding, resourceType, id string) {
	data, err := decodeResource(body)
	if err != nil {
		s.writeJSON(w, encoding, http.StatusBadRequest, notFoundOutcome("Invalid resource."))
		return
	}
	bodyID, _ := data["id"].(string)
	if bodyID == "" {
		s.writeJSON(w, encoding, http.StatusBadRequest, issueOutcome("required", "Missing resource id."))
		return
	}
	if bodyID != id {
		diagnostics := fmt.Sprintf("The resource id `%s` doesn't match the endpoints id `%s`.", bodyID, id)
		s.writeJSON(w, encoding, http.StatusBadRequest, issueOutcome("invariant", diagnostics))
		return
	}
	s.writeCreate(w, encoding, resourceType, id, data)
}

// handleDelete removes an instance idempotently. R4 permits deleting a resource
// that never existed, so both paths answer 204 with a delete ETag.
func (s *Server) handleDelete(w http.ResponseWriter, encoding, resourceType, id string) {
	version := s.store.remove(resourceType, id)
	w.Header().Set("ETag", fmt.Sprintf(`W/"%d"`, version))
	w.WriteHeader(http.StatusNoContent)
}

// remove drops a resource and returns the version the deletion records: the
// previous version plus one, or 1 when nothing was stored.
func (s *Store) remove(resourceType, id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	byID := s.resources[resourceType]
	if byID == nil {
		return 1
	}
	existing, ok := byID[id]
	if !ok {
		return 1
	}
	delete(byID, id)
	return existing.version + 1
}

// issueOutcome renders a single-issue OperationOutcome with the given code.
func issueOutcome(code, diagnostics string) map[string]any {
	return map[string]any{
		fieldResourceType: outcomeType,
		fieldIssue: []any{map[string]any{
			fieldSeverity: severityError, fieldCode: code, fieldDiagnostics: diagnostics,
		}},
	}
}
