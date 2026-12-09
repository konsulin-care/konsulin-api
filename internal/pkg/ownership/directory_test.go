package ownership

import (
	"encoding/json"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// practitionerFixture is a Practitioner carrying every public field plus the
// private fields the public projection must drop.
const practitionerFixture = `{
	"resourceType":"Practitioner",
	"id":"prac-1",
	"meta":{"versionId":"1"},
	"active":true,
	"name":[{"given":["Ada"],"family":"Lovelace"}],
	"telecom":[{"system":"email","value":"ada@example.com"}],
	"address":[{"line":["1 Main Street"]}],
	"gender":"female",
	"birthDate":"1990-01-01",
	"photo":[{"url":"https://example.com/ada.png"}],
	"qualification":[{"code":{"text":"MD"}}],
	"communication":[{"coding":[{"system":"urn:ietf:bcp:47","code":"en"}]}],
	"identifier":[{"system":"https://example.com/mrn","value":"123"}]
}`

// TestProjectPublicFields_PractitionerReduced is the T1 assertion: a non-owner
// Practitioner keeps only the public directory fields.
func TestProjectPublicFields_PractitionerReduced(t *testing.T) {
	out, changed := ProjectPublicFields([]byte(practitionerFixture), constvars.ResourcePractitioner, NewContext())
	require.True(t, changed, "a non-owner Practitioner must be reduced")

	var got map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(out, &got))

	for _, field := range []string{
		"resourceType", "id", "meta", "name", "photo", "gender", "qualification", "communication",
	} {
		assert.Contains(t, got, field, "public field %q must survive", field)
	}
	for _, field := range []string{"active", "telecom", "address", "birthDate", "identifier"} {
		assert.NotContains(t, got, field, "private field %q must be dropped", field)
	}
	assert.Len(t, got, 8, "only the public field set may remain")
}

// TestHoldsFullRead_Practitioner is the T1 assertion: owners, Clinic Admin
// coding holders and Superadmins see full Practitioner fields.
func TestHoldsFullRead_Practitioner(t *testing.T) {
	superadmin := NewContext()
	superadmin.HasSuperadminRole = true

	tests := []struct {
		name string
		oc   *OwnershipContext
		want bool
	}{
		{name: "owner", oc: practitionerOC("prac-1"), want: true},
		{name: "another practitioner", oc: practitionerOC("prac-2")},
		{name: "clinic admin", oc: practitionerOC("prac-2", CodingClinicAdmin), want: true},
		{name: "superadmin", oc: superadmin, want: true},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want,
				HoldsFullRead([]byte(practitionerFixture), constvars.ResourcePractitioner, tc.oc))
		})
	}
}

// TestProjectPublicFields_Noop is the T1 assertion: full-read callers and
// resource types without PublicFields are returned untouched.
func TestProjectPublicFields_Noop(t *testing.T) {
	owner := practitionerOC("prac-1")
	out, changed := ProjectPublicFields([]byte(practitionerFixture), constvars.ResourcePractitioner, owner)
	assert.False(t, changed, "the owner must keep full fields")
	assert.Equal(t, []byte(practitionerFixture), out)

	organization := []byte(`{"resourceType":"Organization","id":"org-1","name":"Clinic"}`)
	out, changed = ProjectPublicFields(organization, constvars.ResourceOrganization, NewContext())
	assert.False(t, changed, "a type without PublicFields must not be reduced")
	assert.Equal(t, organization, out)
}
