package blazefake

import (
	"fmt"
	"net/url"
	"strings"
)

// includeFields maps a supported "_include=SourceType:param" pair to the field
// holding the referenced resource(s). Unsupported pairs are ignored so the
// fake never filters matches because of an include it does not implement.
var includeFields = map[string]string{
	"PractitionerRole:practitioner":      "practitioner",
	"PractitionerRole:organization":      "organization",
	"PractitionerRole:location":          "location",
	"PractitionerRole:healthcareService": "healthcareService",
	"PractitionerRole:service":           "healthcareService",
	"Location:organization":              "managingOrganization",
	"Slot:schedule":                      "schedule",
}

// includeEntries appends the resources referenced by supported _include params
// as Bundle include entries. Matched entries are never duplicated.
//
// Parameters: matched are the search matches; query is the original query.
// Returns: the include entries in query order.
func (s *Server) includeEntries(matched []map[string]any, query url.Values) []any {
	seen := make(map[string]struct{}, len(matched))
	for _, data := range matched {
		seen[resourceKey(data)] = struct{}{}
	}
	entries := make([]any, 0)
	for _, value := range query["_include"] {
		entries = s.appendIncludes(entries, matched, value, seen)
	}
	return entries
}

// appendIncludes appends the entries for one _include value.
// Parameters: entries is the current include list; matched are the search
// matches; value is one raw include value; seen deduplicates resource keys.
// Returns: the extended include list.
func (s *Server) appendIncludes(entries []any, matched []map[string]any, value string, seen map[string]struct{}) []any {
	sourceType, param, ok := parseInclude(value)
	if !ok {
		return entries
	}
	field, ok := includeFields[sourceType+":"+param]
	if !ok {
		return entries
	}
	for _, data := range matched {
		if data["resourceType"] != sourceType {
			continue
		}
		for _, ref := range referenceStrings(data[field]) {
			entry, ok := s.includeEntry(ref, seen)
			if ok {
				entries = append(entries, entry)
			}
		}
	}
	return entries
}

// includeEntry builds one include entry for a reference, or reports that the
// target is missing or already present.
// Parameters: ref is the reference value; seen deduplicates resource keys.
// Returns: the entry and whether it was appended.
func (s *Server) includeEntry(ref string, seen map[string]struct{}) (any, bool) {
	targetType, targetID := referenceTarget(ref)
	if targetType == "" || targetID == "" {
		return nil, false
	}
	key := targetType + "/" + targetID
	if _, exists := seen[key]; exists {
		return nil, false
	}
	target, _, found := s.store.get(targetType, targetID)
	if !found {
		return nil, false
	}
	seen[key] = struct{}{}
	return map[string]any{
		"fullUrl":  fmt.Sprintf("%s%s/%s/%s", s.URL(), basePath, targetType, targetID),
		"resource": target,
		"search":   map[string]any{"mode": "include"},
	}, true
}

// parseInclude splits a _include value into source type and search param.
// Parameters: value is the raw include value (SourceType:param or
// SourceType:param:TargetType).
// Returns: source type, param, and whether the value is well-formed.
func parseInclude(value string) (string, string, bool) {
	parts := strings.Split(value, ":")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// referenceStrings collects every "reference" value nested under value.
// Parameters: value is the JSON-like include field.
// Returns: the reference strings in traversal order.
func referenceStrings(value any) []string {
	switch typed := value.(type) {
	case map[string]any:
		out := make([]string, 0, 1)
		if ref, ok := typed["reference"].(string); ok {
			out = append(out, ref)
		}
		for key, item := range typed {
			if key == "reference" {
				continue
			}
			out = append(out, referenceStrings(item)...)
		}
		return out
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			out = append(out, referenceStrings(item)...)
		}
		return out
	default:
		return nil
	}
}

// referenceTarget reduces a FHIR reference to resource type and id.
// Parameters: ref is a relative or absolute reference.
// Returns: target type and id, or empty strings when the reference is unusable.
func referenceTarget(ref string) (string, string) {
	parts := strings.Split(strings.TrimSuffix(ref, "/"), "/")
	if len(parts) < 2 {
		return "", ""
	}
	return parts[len(parts)-2], parts[len(parts)-1]
}

// resourceKey returns the "Type/id" key for one stored resource.
// Parameters: data is the stored resource.
// Returns: the lookup key.
func resourceKey(data map[string]any) string {
	resourceType, _ := data["resourceType"].(string)
	id, _ := data["id"].(string)
	return resourceType + "/" + id
}
