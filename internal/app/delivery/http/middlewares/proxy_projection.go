package middlewares

import (
	"encoding/json"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/ownership"
)

// applyPublicFieldProjection reduces every resource in a response body whose
// ownership rule declares PublicFields and whose caller does not hold full
// read. It handles a single resource and every Bundle entry. Non-Practitioner
// entries and unparseable bodies are left untouched.
//
// Parameters: body is the decoded FHIR response body; oc is the caller's
// ownership context.
// Returns: the projected body and whether it changed.
func applyPublicFieldProjection(body []byte, oc *ownership.OwnershipContext) ([]byte, bool) {
	resourceType := extractResourceTypeFromJSON(body)
	if resourceType == "" {
		return body, false
	}
	if resourceType != constvars.ResourceBundle {
		return ownership.ProjectPublicFields(body, resourceType, oc)
	}
	return projectBundlePublicFields(body, oc)
}

// projectBundlePublicFields projects the resources inside a FHIR Bundle and
// leaves other resource types untouched.
//
// Parameters: body is the Bundle JSON; oc is the caller's ownership context.
// Returns: the projected Bundle and whether any entry changed.
func projectBundlePublicFields(body []byte, oc *ownership.OwnershipContext) ([]byte, bool) {
	var bundle Bundle
	if err := json.Unmarshal(body, &bundle); err != nil {
		return body, false
	}
	changed := false
	for i := range bundle.Entry {
		resourceType := extractResourceTypeFromJSON(bundle.Entry[i].Resource)
		if resourceType == "" {
			continue
		}
		projected, projectedChanged := ownership.ProjectPublicFields(bundle.Entry[i].Resource, resourceType, oc)
		if !projectedChanged {
			continue
		}
		bundle.Entry[i].Resource = projected
		changed = true
	}
	if !changed {
		return body, false
	}
	out, err := json.Marshal(bundle)
	if err != nil {
		return body, false
	}
	return out, true
}
