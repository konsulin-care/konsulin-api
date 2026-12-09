package blazefake_test

import (
	"net/http"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/testkit/blazefake"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// includeEntry finds the Bundle entry for a resource type and returns its
// resource and search block.
func includeEntry(t *testing.T, bundle map[string]any, resourceType string) (map[string]any, map[string]any) {
	t.Helper()
	entries, ok := bundle["entry"].([]any)
	require.True(t, ok, "bundle must carry entries: %v", bundle)
	for _, entry := range entries {
		typed, ok := entry.(map[string]any)
		require.True(t, ok, "entry must be an object: %v", entry)
		resource, ok := typed["resource"].(map[string]any)
		require.True(t, ok, "entry must carry a resource: %v", typed)
		if resource["resourceType"] == resourceType {
			search, _ := typed["search"].(map[string]any)
			return resource, search
		}
	}
	t.Fatalf("bundle has no %s entry", resourceType)
	return nil, nil
}

// TestIncludeAppendsReferencedPractitioner is the T4 assertion that a supported
// include appends the referenced resource as an include entry.
func TestIncludeAppendsReferencedPractitioner(t *testing.T) {
	t.Parallel()
	fake := blazefake.NewStrict(t)
	fake.Seed(map[string]any{"resourceType": "Practitioner", "id": "prac-1", "name": []any{map[string]any{"family": "Lovelace"}}})
	fake.Seed(map[string]any{
		"resourceType": "PractitionerRole",
		"id":           "role-1",
		"practitioner": map[string]any{"reference": "Practitioner/prac-1"},
	})

	resp, body := get(t, fake.URL()+"/fhir/PractitionerRole?_id=role-1&_include=PractitionerRole:practitioner")
	require.Equal(t, http.StatusOK, resp.StatusCode, "include search must succeed: %s", body)
	bundle := decode(t, body)

	_, roleSearch := includeEntry(t, bundle, "PractitionerRole")
	assert.Equal(t, "match", roleSearch["mode"], "the role must stay a match entry")

	practitioner, search := includeEntry(t, bundle, "Practitioner")
	assert.Equal(t, "prac-1", practitioner["id"])
	assert.Equal(t, "include", search["mode"], "the Practitioner must be an include entry")
}

// TestIncludeUnsupportedIsHarmless is the T4 assertion that an unsupported
// include neither filters matches nor appends entries.
func TestIncludeUnsupportedIsHarmless(t *testing.T) {
	t.Parallel()
	fake := blazefake.NewStrict(t)
	fake.Seed(map[string]any{"resourceType": "PractitionerRole", "id": "role-1"})

	resp, body := get(t, fake.URL()+"/fhir/PractitionerRole?_id=role-1&_include=Patient:general-practitioner")
	require.Equal(t, http.StatusOK, resp.StatusCode, "unsupported include must not fail: %s", body)
	bundle := decode(t, body)

	entries, ok := bundle["entry"].([]any)
	require.True(t, ok)
	assert.Len(t, entries, 1, "only the matching role is returned")
	resource, _ := includeEntry(t, bundle, "PractitionerRole")
	assert.Equal(t, "role-1", resource["id"])
}
