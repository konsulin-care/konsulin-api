package blazefake

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type resource struct {
	data    map[string]any
	version int
}

const fieldURL = "url"

// Store is a concurrency-safe, in-memory FHIR resource store.
type Store struct {
	mu        sync.RWMutex
	resources map[string]map[string]*resource
}

// NewStore creates an empty in-memory store.
func NewStore() *Store { return &Store{resources: map[string]map[string]*resource{}} }

func (s *Store) put(resourceType, id string, data map[string]any) (map[string]any, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	byID := s.resources[resourceType]
	if byID == nil {
		byID = map[string]*resource{}
		s.resources[resourceType] = byID
	}
	version := 1
	if existing, ok := byID[id]; ok {
		version = existing.version + 1
	}
	meta, _ := data["meta"].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
	}
	meta["versionId"] = strconv.Itoa(version)
	meta["lastUpdated"] = time.Now().UTC().Format(time.RFC3339)
	data[fieldResourceType], data["id"], data["meta"] = resourceType, id, meta
	byID[id] = &resource{data: data, version: version}
	return data, version
}

func (s *Store) get(resourceType, id string) (map[string]any, int, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	found, ok := s.resources[resourceType][id]
	if !ok {
		return nil, 0, false
	}
	return found.data, found.version, true
}

func (s *Store) hasType(resourceType string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.resources[resourceType] != nil
}

func (s *Store) typeList(resourceType string) []map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	byID := s.resources[resourceType]
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		out = append(out, byID[id].data)
	}
	return out
}

// control params are consumed by the fake rather than treated as filters.
var control = map[string]bool{
	"_id":       true,
	"_sort":     true,
	"_summary":  true,
	"_count":    true,
	"_offset":   true,
	"_total":    true,
	"_format":   true,
	"_elements": true,
}

func (s *Store) search(resourceType string, query url.Values) []map[string]any {
	matched := make([]map[string]any, 0)
	for _, data := range s.typeList(resourceType) {
		if matches(data, query) {
			matched = append(matched, data)
		}
	}
	field := strings.TrimPrefix(query.Get("_sort"), "-")
	if field != "" {
		descending := strings.HasPrefix(query.Get("_sort"), "-")
		sort.SliceStable(matched, func(i, j int) bool {
			left, _ := matched[i][field].(string)
			right, _ := matched[j][field].(string)
			return left > right == descending
		})
	}
	return matched
}

func matches(data map[string]any, query url.Values) bool {
	for key, values := range query {
		field := data[key]
		if strings.HasPrefix(key, "_include") || strings.HasPrefix(key, "_revinclude") {
			continue
		}
		if key == "_id" {
			field = data["id"]
		} else if control[key] {
			continue
		}
		if !anyMatch(values, collectStrings(field)) {
			return false
		}
	}
	return true
}

func anyMatch(expected, actual []string) bool {
	for _, want := range expected {
		if i := strings.LastIndex(want, "|"); i >= 0 {
			want = want[i+1:]
		}
		for _, value := range actual {
			if value == want {
				return true
			}
		}
	}
	return len(expected) == 0
}

func collectStrings(value any) []string {
	switch typed := value.(type) {
	case string:
		return []string{typed}
	case float64:
		return []string{strconv.FormatFloat(typed, 'f', -1, 64)}
	case []any:
		var out []string
		for _, item := range typed {
			out = append(out, collectStrings(item)...)
		}
		return out
	case map[string]any:
		var out []string
		if ref, ok := typed["reference"].(string); ok {
			out = append(out, ref)
		}
		for key, item := range typed {
			if key != "reference" {
				out = append(out, collectStrings(item)...)
			}
		}
		return out
	}
	return nil
}

// searchBundle renders matched resources the way Blaze renders a searchset.
func (s *Server) searchBundle(resourceType string, query url.Values) map[string]any {
	matched := s.store.search(resourceType, query)
	summary := query.Get("_summary")
	bundle := map[string]any{fieldResourceType: "Bundle", "type": "searchset"}
	if _, sorted := query["_sort"]; !sorted || summary == "count" {
		bundle["total"] = len(matched)
	}
	self := s.searchURL(resourceType, query)
	links := []any{map[string]any{fieldRelation: "self", fieldURL: self}}
	if summary == "count" {
		bundle["link"] = links
		return bundle
	}
	page := matched
	if count, err := strconv.Atoi(query.Get("_count")); err == nil && count > 0 {
		offset := 0
		if parsed, err := strconv.Atoi(query.Get("_offset")); err == nil {
			offset = min(parsed, len(matched))
		}
		end := min(offset+count, len(matched))
		links = append(links, map[string]any{fieldRelation: "first", fieldURL: self})
		if end < len(matched) {
			next := url.Values{}
			for key, values := range query {
				next[key] = values
			}
			next.Set("_offset", strconv.Itoa(end))
			links = append(links, map[string]any{fieldRelation: "next", fieldURL: s.searchURL(resourceType, next)})
		}
		page = matched[offset:end]
	}
	bundle["link"] = links
	entries := make([]any, 0, len(page))
	for _, data := range page {
		id, _ := data["id"].(string)
		entries = append(entries, map[string]any{
			"fullUrl":  fmt.Sprintf("%s%s/%s/%s", s.URL(), basePath, resourceType, id),
			"resource": data,
			"search":   map[string]any{"mode": "match"},
		})
	}
	entries = append(entries, s.includeEntries(page, query)...)
	bundle["entry"] = entries
	return bundle
}

func (s *Server) searchURL(resourceType string, query url.Values) string {
	base := fmt.Sprintf("%s%s/%s", s.URL(), basePath, resourceType)
	if encoded := query.Encode(); encoded != "" {
		return base + "?" + encoded
	}
	return base
}

func decodeResource(value any) (map[string]any, error) {
	switch typed := value.(type) {
	case map[string]any:
		return typed, nil
	case json.RawMessage:
		return unmarshalObject(typed)
	case []byte:
		return unmarshalObject(typed)
	case string:
		return unmarshalObject([]byte(typed))
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		return unmarshalObject(encoded)
	}
}

func unmarshalObject(data []byte) (map[string]any, error) {
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, fmt.Errorf("empty JSON object")
	}
	return out, nil
}

func notFoundOutcome(diagnostics string) map[string]any {
	issue := map[string]any{"severity": "error", "code": "not-found"}
	if diagnostics != "" {
		issue["diagnostics"] = diagnostics
	}
	return map[string]any{fieldResourceType: "OperationOutcome", "issue": []any{issue}}
}

func missingDiagnostics(resourceType, id string) string {
	return fmt.Sprintf("Resource `%s/%s` was not found.", resourceType, id)
}

// transactionResponse applies a transaction Bundle and renders its response.
func (s *Server) transactionResponse(body []byte) map[string]any {
	bundle, err := decodeResource(body)
	if err != nil {
		return notFoundOutcome("Invalid bundle.")
	}
	entries, _ := bundle["entry"].([]any)
	responses := make([]any, 0, len(entries))
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		request, _ := entry["request"].(map[string]any)
		resource, _ := entry["resource"].(map[string]any)
		method, _ := request["method"].(string)
		resourceType, _ := resource[fieldResourceType].(string)
		id, _ := resource["id"].(string)
		if method != http.MethodPut && method != http.MethodPost {
			responses = append(responses, map[string]any{"response": map[string]any{fieldStatus: "200 OK"}})
			continue
		}
		_, version := s.store.put(resourceType, id, resource)
		location := fmt.Sprintf("%s%s/%s/%s/_history/%d", s.URL(), basePath, resourceType, id, version)
		result := map[string]any{fieldStatus: "201 Created", "location": location, "etag": fmt.Sprintf(`W/"%d"`, version)}
		responses = append(responses, map[string]any{"response": result})
	}
	return map[string]any{fieldResourceType: "Bundle", "type": "transaction-response", "entry": responses}
}
