package ownership

import (
	"encoding/json"

	"github.com/tidwall/gjson"
)

// practitionerPublicFields is the public directory representation of a
// Practitioner. resourceType is structural and always retained.
var practitionerPublicFields = []string{
	"resourceType", "id", "meta", "name", "photo", "gender", "qualification", "communication",
}

// HoldsFullRead reports whether the caller may read the full representation of
// a resource whose rule declares PublicFields. Full read is held by a
// Superadmin, by a caller holding one of the rule's CodeAllow codings (for
// example a Clinic Admin reading the Practitioner directory), or by an owner
// whose identity matches the rule's Refs.
//
// Parameters: raw is the resource JSON; resourceType selects the rule; oc is
// the caller's ownership context.
// Returns: true when the caller may see every field.
func HoldsFullRead(raw []byte, resourceType string, oc *OwnershipContext) bool {
	rule, ok := Rules[resourceType]
	if !ok || oc == nil {
		return false
	}
	if oc.HasSuperadminRole {
		return true
	}
	if len(rule.CodeAllow) > 0 && holdsAnyCoding(oc, rule.CodeAllow) {
		return true
	}
	matched, err := matchRuleRefs(raw, rule, oc)
	return err == nil && matched
}

// ProjectPublicFields reduces a resource to its rule's PublicFields when the
// caller does not hold full read. Rules without PublicFields, full-read
// callers and unparseable bodies are returned unchanged.
//
// Parameters: raw is the resource JSON; resourceType selects the rule; oc is
// the caller's ownership context.
// Returns: the projected body and whether it changed.
func ProjectPublicFields(raw []byte, resourceType string, oc *OwnershipContext) ([]byte, bool) {
	rule, ok := Rules[resourceType]
	if !ok || len(rule.PublicFields) == 0 {
		return raw, false
	}
	if HoldsFullRead(raw, resourceType, oc) {
		return raw, false
	}
	if !gjson.ValidBytes(raw) {
		return raw, false
	}

	var resource map[string]json.RawMessage
	if err := json.Unmarshal(raw, &resource); err != nil {
		return raw, false
	}
	keep := make(map[string]struct{}, len(rule.PublicFields))
	for _, field := range rule.PublicFields {
		keep[field] = struct{}{}
	}
	projected := make(map[string]json.RawMessage, len(keep))
	changed := false
	for field, value := range resource {
		if _, ok := keep[field]; ok {
			projected[field] = value
			continue
		}
		changed = true
	}
	if !changed {
		return raw, false
	}
	out, err := json.Marshal(projected)
	if err != nil {
		return raw, false
	}
	return out, true
}
