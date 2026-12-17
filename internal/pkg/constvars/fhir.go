package constvars

type ResourceType string

const (
	ResourcePatient                  = "Patient"
	ResourceGroup                    = "Group"
	ResourceClinician                = "Clinician"
	ResourceObservation              = "Observation"
	ResourceCondition                = "Condition"
	ResourceMedication               = "Medication"
	ResourceProcedure                = "Procedure"
	ResourceEncounter                = "Encounter"
	ResourceAllergyIntolerance       = "AllergyIntolerance"
	ResourceImmunization             = "Immunization"
	ResourceAppointment              = "Appointment"
	ResourceCarePlan                 = "CarePlan"
	ResourceChargeItemDefinition     = "ChargeItemDefinition"
	ResourceDiagnosticReport         = "DiagnosticReport"
	ResourcePractitionerRole         = "PractitionerRole"
	ResourcePractitioner             = "Practitioner"
	ResourceSchedule                 = "Schedule"
	ResourceSlot                     = "Slot"
	ResourceOrganization             = "Organization"
	ResourceQuestionnaire            = "Questionnaire"
	ResourceQuestionnaireResponse    = "QuestionnaireResponse"
	ResourceResearchStudy            = "ResearchStudy"
	ResourceResearchSubject          = "ResearchSubject"
	ResourceConsent                  = "Consent"
	ResourceDevice                   = "Device"
	ResourceLocation                 = "Location"
	ResourceHealthcareService        = "HealthcareService"
	ResourceServiceRequest           = "ServiceRequest"
	ResourceInvoice                  = "Invoice"
	ResourcePaymentReconciliation    = "PaymentReconciliation"
	ResourcePaymentNotice            = "PaymentNotice"
	ResourceMedicationRequest        = "MedicationRequest"
	ResourceMedicationAdministration = "MedicationAdministration"
	ResourceCommunication            = "Communication"
	ResourcePlanDefinition           = "PlanDefinition"
)

const (
	FhirFetchResourceTypeAll   = "all"
	FhirFetchResourceTypePaged = "paged"
)

const (
	FhirSlotStatusBusy = "busy"
)

const (
	FhirMonetaryComponentStatusBase          = "base"
	FhirMonetaryComponentStatusSurcharge     = "surcharge"
	FhirMonetaryComponentStatusDiscount      = "discount"
	FhirMonetaryComponentStatusTax           = "tax"
	FhirMonetaryComponentStatusInformational = "informational"
)

const (
	FhirAppointmentStatusBooked    = "booked"
	FhirAppointmentStatusProposed  = "proposed"
	FhirAppointmentStatusPending   = "pending"
	FhirAppointmentStatusFulfilled = "fulfilled"
	FhirAppointmentStatusArrived   = "arrived"
	FhirAppointmentStatusCancelled = "cancelled"
)

const (
	FhirParticipantStatusAccepted    = "accepted"
	FhirParticipantStatusDeclined    = "declined"
	FhirParticipantStatusTentative   = "tentative"
	FhirParticipantStatusNeedsAction = "needs-action"
)

const (
	FhirChargeItemDefinitionStatusActive  = "active"
	FhirChargeItemDefinitionStatusDraft   = "draft"
	FhirChargeItemDefinitionStatusRetired = "retired"
	FhirChargeItemDefinitionStatusUnknown = "unknown"
)

const (
	FhirObservationStatusRegistered     = "registered"
	FhirObservationStatusPreliminary    = "preliminary"
	FhirObservationStatusFinal          = "final"
	FhirObservationStatusAmended        = "amended"
	FhirObservationStatusCorrected      = "corrected"
	FhirObservationStatusCancelled      = "cancelled"
	FhirObservationStatusEnteredInError = "entered-in-error"
	FhirObservationStatusUnknown        = "unknown"
	FhirObservationJournalTitle         = "Journal Title"
	FhirObservationJournalBody          = "Journal Body"
)

const (
	FhirCurrencyPrefixIndonesia = "Rp"
)

const (
	DEFAULT_CLINICIAN_PRACTICE_START_TIME_PARAMS = "00:00:00"
	DEFAULT_CLINICIAN_PRACTICE_END_TIME_PARAMS   = "23:59:59"

	DEFAULT_CLINICIAN_DESIRED_DAYS_PARAMS = "sun,mon,tue,wed,thu,fri,sat"
)

// FHIR reference prefix constants for building and parsing resource references.
const (
	FHIRRefPrefixPatient           = "Patient/"
	FHIRRefPrefixInvoice           = "Invoice/"
	FHIRRefPrefixPractitionerRole  = "PractitionerRole/"
	FHIRRefPrefixHealthcareService = "HealthcareService/"
	FHIRRefPrefixPractitioner      = "Practitioner/"
	FHIRRefPrefixSchedule          = "Schedule/"
)

const (
	FhirSupertokenSystemIdentifier      = "https://login.konsulin.care/userid"
	KonsulinOmnichannelSystemIdentifier = "https://login.konsulin.care/chatwoot-id"
)

// PractitionerRole coding constants from the FHIR R4 practitioner-role value set:
// https://hl7.org/fhir/R4/valueset-practitioner-role.html
const (
	FhirPractitionerRoleCodeResearcher          = "researcher"
	FhirPractitionerRoleCodeAdministrativeStaff = "224608005"

	FhirPractitionerRoleSystemHL7    = "http://terminology.hl7.org/CodeSystem/practitioner-role"
	FhirPractitionerRoleSystemSnomed = "http://snomed.info/sct"

	FhirPractitionerRoleDisplayResearcher          = "Researcher"
	FhirPractitionerRoleDisplayAdministrativeStaff = "Administrative healthcare staff"
)

// ResearchStudy party constants. Collaborators are carried in the FHIR R5
// ResearchStudy.associatedParty extension (as defined by the FHIR R5
// ResearchStudy structure), and mirrored into meta.tag so Blaze can index them.
//
// The konsulin.care/fhir/CodeSystem values below are FHIR canonical identifiers,
// not endpoints: they are never dereferenced over HTTP, and their scheme must
// stay http:// because changing it would change stored tag identity in Blaze.
const (
	// FhirResearchStudyAssociatedPartyExtensionURL is the root extension URL
	// holding one entry per study party.
	FhirResearchStudyAssociatedPartyExtensionURL = "http://hl7.org/fhir/5.0/StructureDefinition/extension-ResearchStudy.associatedParty"
	// FhirResearchStudyPartyRoleSystem is the code system of the extension's
	// role sub-extension.
	FhirResearchStudyPartyRoleSystem = "http://hl7.org/fhir/research-study-party-role"
	// FhirResearchStudyPartyRoleCollaborator is the role code marking a party
	// as a study collaborator.
	FhirResearchStudyPartyRoleCollaborator = "collaborator"

	// FhirResearchStudyCollaboratorOrganizationTagSystem indexes a
	// collaborating Organization (tag code = bare Organization id).
	FhirResearchStudyCollaboratorOrganizationTagSystem = "http://konsulin.care/fhir/CodeSystem/research-collaborator-organization" // NOSONAR
	// FhirResearchStudyCollaboratorPractitionerRoleTagSystem indexes a
	// collaborating PractitionerRole (tag code = bare PractitionerRole id).
	FhirResearchStudyCollaboratorPractitionerRoleTagSystem = "http://konsulin.care/fhir/CodeSystem/research-collaborator-practitioner-role" // NOSONAR
	// FhirResearchRecruitedByOrganizationTagSystem tags a ResearchSubject (and
	// every research QuestionnaireResponse) with the Organization id the
	// participant was recruited through.
	FhirResearchRecruitedByOrganizationTagSystem = "http://konsulin.care/fhir/CodeSystem/research-recruited-by-organization" // NOSONAR
)
