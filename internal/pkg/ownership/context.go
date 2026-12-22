package ownership

import "github.com/konsulin-care/konsulin-api/internal/pkg/constvars"

// OwnershipContext describes the FHIR identities (Patient, Practitioner,
// PractitionerRole, Person) a caller owns for the current request, plus the
// practitioner-role codings (system|code) the caller holds. It is built once
// per request and reused by every ownership decision in the request.
type OwnershipContext struct {
	HasPatientRole      bool
	HasPractitionerRole bool
	// HoldsPractitionerRole is true only when the session genuinely holds the
	// Konsulin Practitioner role. It is distinct from HasPractitionerRole,
	// which Researcher and Clinic Admin sessions also set (they resolve as
	// practitioners): relationship-based seeding (own Patient record,
	// PractitionerRole ids) is gated on this flag, never on the synthetic
	// HasPractitionerRole.
	HoldsPractitionerRole bool
	HasSuperadminRole     bool
	PatientIDs            map[string]struct{}
	PractitionerIDs       map[string]struct{}
	PractitionerRoleIDs   map[string]struct{}
	// ResearcherRoles maps the caller's active researcher PractitionerRole ids
	// to the Organization id the role belongs to (empty when unset). It is
	// deliberately separate from PractitionerRoleIDs: researcher roles gate
	// ResearchStudy writes and the research databank export, they never widen
	// generic PractitionerRole read ownership.
	ResearcherRoles map[string]string
	// PractitionerRoleCodings holds "system|code" pairs, e.g.
	// "http://terminology.hl7.org/CodeSystem/practitioner-role|researcher".
	PractitionerRoleCodings map[string]struct{}
	PersonIDs               map[string]struct{}
}

// NewContext returns an OwnershipContext with initialized maps.
func NewContext() *OwnershipContext {
	return &OwnershipContext{
		PatientIDs:              map[string]struct{}{},
		PractitionerIDs:         map[string]struct{}{},
		PractitionerRoleIDs:     map[string]struct{}{},
		ResearcherRoles:         map[string]string{},
		PractitionerRoleCodings: map[string]struct{}{},
		PersonIDs:               map[string]struct{}{},
	}
}

// AddPatientID records a patient the caller owns.
func (oc *OwnershipContext) AddPatientID(id string) {
	if id != "" {
		oc.PatientIDs[id] = struct{}{}
	}
}

// AddPractitionerID records a practitioner the caller owns.
func (oc *OwnershipContext) AddPractitionerID(id string) {
	if id != "" {
		oc.PractitionerIDs[id] = struct{}{}
	}
}

// AddPractitionerRoleID records a practitioner role the caller owns.
func (oc *OwnershipContext) AddPractitionerRoleID(id string) {
	if id != "" {
		oc.PractitionerRoleIDs[id] = struct{}{}
	}
}

// AddPersonID records a Person resource the caller owns.
func (oc *OwnershipContext) AddPersonID(id string) {
	if id != "" {
		oc.PersonIDs[id] = struct{}{}
	}
}

// AddResearcherRole records one of the caller's active researcher
// PractitionerRoles together with the Organization id it belongs to.
// Parameters: id is the PractitionerRole id; orgID is the bare Organization id
// ("" when the role names no organization).
func (oc *OwnershipContext) AddResearcherRole(id, orgID string) {
	if id == "" {
		return
	}
	oc.ResearcherRoles[id] = orgID
}

// HoldsResearcherRole reports whether the caller holds the given researcher
// PractitionerRole.
// Parameters: id is the PractitionerRole id.
// Returns: true when the role is one of the caller's active researcher roles.
func (oc *OwnershipContext) HoldsResearcherRole(id string) bool {
	_, ok := oc.ResearcherRoles[id]
	return ok
}

// AddCoding records a practitioner-role coding the caller holds as a
// "system|code" string. Pass the Phase 1 constants, e.g.
// constvars.FhirPractitionerRoleSystemHL7 and
// constvars.FhirPractitionerRoleCodeResearcher.
func (oc *OwnershipContext) AddCoding(system, code string) {
	if system != "" && code != "" {
		oc.PractitionerRoleCodings[system+"|"+code] = struct{}{}
	}
}

// HoldsCoding reports whether the caller holds the given "system|code" coding.
func (oc *OwnershipContext) HoldsCoding(systemCode string) bool {
	_, ok := oc.PractitionerRoleCodings[systemCode]
	return ok
}

// Coding constants used by code-conditioned rules.
const (
	// CodingResearcher is the "system|code" pair for the Researcher role.
	CodingResearcher = constvars.FhirPractitionerRoleSystemHL7 + "|" + constvars.FhirPractitionerRoleCodeResearcher
	// CodingClinicAdmin is the "system|code" pair for the Clinic Admin role.
	CodingClinicAdmin = constvars.FhirPractitionerRoleSystemSnomed + "|" + constvars.FhirPractitionerRoleCodeAdministrativeStaff
)
