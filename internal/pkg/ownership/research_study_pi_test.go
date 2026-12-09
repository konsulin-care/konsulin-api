package ownership

import (
	"errors"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// researcherOC builds an ownership context for a researcher holding the given
// PractitionerRoles (role id -> organization id).
// Parameters: roles are "roleID=orgID" pairs.
// Returns: the context with the caller's Practitioner id "prac-1".
func researcherOC(roles ...string) *OwnershipContext {
	oc := NewContext()
	oc.HasPractitionerRole = true
	oc.AddPractitionerID("prac-1")
	oc.AddCoding(constvars.FhirPractitionerRoleSystemHL7, constvars.FhirPractitionerRoleCodeResearcher)
	for _, entry := range roles {
		for i := 0; i < len(entry); i++ {
			if entry[i] == '=' {
				oc.AddResearcherRole(entry[:i], entry[i+1:])
				break
			}
		}
	}
	return oc
}

// studyBody renders a ResearchStudy body with the given principal investigator
// reference.
// Parameters: ref is the principalInvestigator reference ("" omits the field).
// Returns: the resource JSON.
func studyBody(ref string) string {
	if ref == "" {
		return `{"resourceType":"ResearchStudy","status":"active"}`
	}
	return `{"resourceType":"ResearchStudy","status":"active","principalInvestigator":{"reference":"` + ref + `"}}`
}

func TestStudyPrincipalInvestigator(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		body string
		want string
	}{
		{name: "relative practitioner role", body: studyBody("PractitionerRole/role-1"), want: "PractitionerRole/role-1"},
		{name: "absolute base url", body: studyBody("https://blaze.example/fhir/PractitionerRole/role-1"), want: "PractitionerRole/role-1"},
		{name: "legacy practitioner", body: studyBody("Practitioner/prac-1"), want: "Practitioner/prac-1"},
		{name: "missing", body: studyBody(""), want: ""},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, StudyPrincipalInvestigator([]byte(tc.body)))
		})
	}
}

func TestValidateStudyCreate(t *testing.T) {
	t.Parallel()
	oc := researcherOC("role-1=org-1", "role-2=org-2")
	superadmin := NewContext()
	superadmin.HasSuperadminRole = true

	tests := []struct {
		name    string
		oc      *OwnershipContext
		body    string
		allowed bool
	}{
		{name: "own researcher role", oc: oc, body: studyBody("PractitionerRole/role-1"), allowed: true},
		{name: "own second researcher role", oc: oc, body: studyBody("PractitionerRole/role-2"), allowed: true},
		{name: "missing principal investigator", oc: oc, body: studyBody("")},
		{name: "practitioner principal investigator", oc: oc, body: studyBody("Practitioner/prac-1")},
		{name: "another researchers role", oc: oc, body: studyBody("PractitionerRole/role-9")},
		{name: "superadmin bypass", oc: superadmin, body: studyBody("PractitionerRole/role-9"), allowed: true},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateStudyCreate([]byte(tc.body), tc.oc)
			if tc.allowed {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.True(t, errors.Is(err, ErrStudyWriteForbidden), "err = %v", err)
		})
	}
}

func TestValidateStudyUpdate(t *testing.T) {
	t.Parallel()
	oc := researcherOC("role-1=org-1")
	superadmin := NewContext()
	superadmin.HasSuperadminRole = true

	tests := []struct {
		name    string
		oc      *OwnershipContext
		stored  string
		body    string
		allowed bool
	}{
		{
			name: "principal investigator keeps own role",
			oc:   oc, stored: studyBody("PractitionerRole/role-1"), body: studyBody("PractitionerRole/role-1"), allowed: true,
		},
		{
			name: "legacy practitioner principal investigator edits",
			oc:   oc, stored: studyBody("Practitioner/prac-1"), body: studyBody("Practitioner/prac-1"), allowed: true,
		},
		{
			name: "stored role belongs to another researcher",
			oc:   oc, stored: studyBody("PractitionerRole/role-9"), body: studyBody("PractitionerRole/role-9"),
		},
		{
			name: "stored legacy principal investigator is another practitioner",
			oc:   oc, stored: studyBody("Practitioner/prac-9"), body: studyBody("Practitioner/prac-9"),
		},
		{
			name: "principal investigator transfer",
			oc:   oc, stored: studyBody("PractitionerRole/role-1"), body: studyBody("PractitionerRole/role-9"),
		},
		{
			name: "legacy principal investigator replaced by own role",
			oc:   oc, stored: studyBody("Practitioner/prac-1"), body: studyBody("PractitionerRole/role-1"),
		},
		{
			name: "superadmin bypass",
			oc:   superadmin, stored: studyBody("PractitionerRole/role-9"), body: studyBody("PractitionerRole/role-1"), allowed: true,
		},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateStudyUpdate([]byte(tc.stored), []byte(tc.body), tc.oc)
			if tc.allowed {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.True(t, errors.Is(err, ErrStudyWriteForbidden), "err = %v", err)
		})
	}
}

func TestOwnershipContext_ResearcherRolesStaySeparate(t *testing.T) {
	t.Parallel()
	oc := researcherOC("role-1=org-1")
	assert.True(t, oc.HoldsResearcherRole("role-1"))
	assert.False(t, oc.HoldsResearcherRole("role-9"))
	assert.Empty(t, oc.PractitionerRoleIDs, "researcher roles must not widen PractitionerRole read ownership")
	assert.Equal(t, "org-1", oc.ResearcherRoles["role-1"])
}
