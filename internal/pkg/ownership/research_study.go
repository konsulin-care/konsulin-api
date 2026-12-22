package ownership

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"

	"github.com/tidwall/gjson"
)

// ErrCollaboratorIndexMismatch reports that a ResearchStudy body's collaborator
// search tags (meta.tag) do not match the collaborator parties declared in its
// associatedParty extensions. The extension is the source of truth; the tags
// exist only so Blaze can index collaborators.
var ErrCollaboratorIndexMismatch = errors.New("research study collaborator tags do not match its associatedParty extensions")

// ValidateCollaboratorIndex checks that the set of collaborator tags in
// meta.tag equals the set of collaborator party references in the
// associatedParty extensions. Both collaborator tag systems are compared:
// Organization ids against the organization tag system and PractitionerRole ids
// against the practitioner-role tag system. Other tags and associatedParty
// entries with another role are ignored.
//
// Parameters: raw is the ResearchStudy JSON body.
// Returns: ErrCollaboratorIndexMismatch (wrapped, naming the offending
// references) when the sets differ or a collaborator party references another
// resource type; an error when the body is not valid JSON; nil when consistent.
func ValidateCollaboratorIndex(raw []byte) error {
	if !gjson.ValidBytes(raw) {
		return errors.New("invalid resource JSON")
	}
	declared, err := collaboratorParties(raw)
	if err != nil {
		return err
	}
	tagged := collaboratorTags(raw)
	if err := compareCollaboratorSets(declared, tagged); err != nil {
		return err
	}
	return nil
}

// collaboratorParties collects the party references of associatedParty
// extensions whose role is collaborator, keyed as "Type/id".
// Parameters: raw is the ResearchStudy JSON body.
// Returns: the declared collaborator references, or an error when a collaborator
// party references a type that has no collaborator tag system.
func collaboratorParties(raw []byte) (map[string]struct{}, error) {
	parties := map[string]struct{}{}
	for _, ext := range gjson.GetBytes(raw, "extension").Array() {
		if ext.Get("url").String() != constvars.FhirResearchStudyAssociatedPartyExtensionURL {
			continue
		}
		sub := ext.Get("extension")
		if !isCollaboratorRole(sub) {
			continue
		}
		ref := normalizeReference(subExtension(sub, "party").Get("valueReference.reference").String())
		if ref == "" {
			continue
		}
		if !isCollaboratorPartyType(ref) {
			return nil, fmt.Errorf("%w: collaborator party %q must reference an Organization or a PractitionerRole", ErrCollaboratorIndexMismatch, ref)
		}
		parties[ref] = struct{}{}
	}
	return parties, nil
}

// isCollaboratorRole reports whether the associatedParty sub-extensions carry
// the collaborator role coding.
// Parameters: sub is the sub-extension array of one associatedParty entry.
// Returns: true when the role codes as collaborator.
func isCollaboratorRole(sub gjson.Result) bool {
	for _, coding := range subExtension(sub, "role").Get("valueCodeableConcept.coding").Array() {
		if coding.Get("system").String() == constvars.FhirResearchStudyPartyRoleSystem &&
			coding.Get("code").String() == constvars.FhirResearchStudyPartyRoleCollaborator {
			return true
		}
	}
	return false
}

// subExtension returns the sub-extension entry with the given url.
// Parameters: sub is the sub-extension array; url is the wanted sub-extension url.
// Returns: the matching entry, or an empty result when absent.
func subExtension(sub gjson.Result, url string) gjson.Result {
	for _, entry := range sub.Array() {
		if entry.Get("url").String() == url {
			return entry
		}
	}
	return gjson.Result{}
}

// collaboratorTags collects the collaborator references declared in meta.tag,
// keyed as "Type/id".
// Parameters: raw is the ResearchStudy JSON body.
// Returns: the tagged collaborator references.
func collaboratorTags(raw []byte) map[string]struct{} {
	tags := map[string]struct{}{}
	for _, tag := range gjson.GetBytes(raw, "meta.tag").Array() {
		system := tag.Get("system").String()
		code := tag.Get("code").String()
		if code == "" {
			continue
		}
		switch system {
		case constvars.FhirResearchStudyCollaboratorOrganizationTagSystem:
			tags[constvars.ResourceOrganization+"/"+code] = struct{}{}
		case constvars.FhirResearchStudyCollaboratorPractitionerRoleTagSystem:
			tags[constvars.ResourcePractitionerRole+"/"+code] = struct{}{}
		}
	}
	return tags
}

// compareCollaboratorSets reports a mismatch when the declared and tagged sets
// differ, naming the missing and extra references.
// Parameters: declared are the extension parties; tagged are the meta.tag parties.
// Returns: ErrCollaboratorIndexMismatch (wrapped) or nil.
func compareCollaboratorSets(declared, tagged map[string]struct{}) error {
	missing := difference(declared, tagged)
	extra := difference(tagged, declared)
	if len(missing) == 0 && len(extra) == 0 {
		return nil
	}
	parts := make([]string, 0, 2)
	if len(missing) > 0 {
		parts = append(parts, "missing collaborator tags for "+strings.Join(missing, ", "))
	}
	if len(extra) > 0 {
		parts = append(parts, "collaborator tags without an extension partner "+strings.Join(extra, ", "))
	}
	return fmt.Errorf("%w: %s", ErrCollaboratorIndexMismatch, strings.Join(parts, "; "))
}

// difference returns the sorted members of a that are absent from b.
// Parameters: a is the source set; b is the set to subtract.
// Returns: the sorted reference list.
func difference(a, b map[string]struct{}) []string {
	out := make([]string, 0, len(a))
	for key := range a {
		if _, ok := b[key]; !ok {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

// isCollaboratorPartyType reports whether a normalized reference targets a
// resource type that has a collaborator tag system.
// Parameters: ref is the normalized "Type/id" reference.
// Returns: true for Organization and PractitionerRole references.
func isCollaboratorPartyType(ref string) bool {
	return strings.HasPrefix(ref, constvars.ResourceOrganization+"/") ||
		strings.HasPrefix(ref, constvars.ResourcePractitionerRole+"/")
}

// normalizeReference reduces a FHIR reference to its "Type/id" form, dropping
// any base URL prefix.
// Parameters: value is the raw reference (relative or absolute).
// Returns: the normalized "Type/id" reference, or "" when empty.
func normalizeReference(value string) string {
	if value == "" {
		return ""
	}
	parts := strings.Split(strings.TrimSuffix(value, "/"), "/")
	if len(parts) < 2 {
		return parts[0]
	}
	return parts[len(parts)-2] + "/" + parts[len(parts)-1]
}
