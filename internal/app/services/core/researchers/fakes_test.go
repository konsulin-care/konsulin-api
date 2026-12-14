package researchers

import (
	"context"
	"sync"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/dto/requests"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
)

// Compile-time assertions that the fakes satisfy the seams they replace.
var (
	_ Identity                                   = (*fakeIdentity)(nil)
	_ contracts.PractitionerFhirClient           = (*fakePractitionerFhirClient)(nil)
	_ contracts.PractitionerRoleFhirClient       = (*fakePractitionerRoleFhirClient)(nil)
	_ contracts.OrganizationFhirClient           = (*fakeOrganizationFhirClient)(nil)
	_ contracts.MagicLinkSender                  = (*fakeMagicLinkSender)(nil)
	_ contracts.ResearcherAffiliationInitializer = (*fakeAffiliationInitializer)(nil)
)

// addRoleCall records one AddRole invocation.
type addRoleCall struct {
	UserID string
	Role   string
}

// fakeIdentity is an in-memory Identity that records every call.
type fakeIdentity struct {
	accounts map[string]*Account
	getErr   error
	getCalls []string

	signInUpAccount Account
	signInUpCreated bool
	signInUpErr     error
	signInUpCalls   []string

	rolesByUser map[string][]string
	rolesErr    error
	rolesCalls  []string

	addRoleErr   error
	addRoleCalls []addRoleCall

	magicLink      string
	magicLinkErr   error
	magicLinkCalls []string
}

// GetUserByEmail returns the configured account for the email or nil.
func (f *fakeIdentity) GetUserByEmail(email string) (*Account, error) {
	f.getCalls = append(f.getCalls, email)
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.accounts[email], nil
}

// SignInUp returns the configured account and created flag.
func (f *fakeIdentity) SignInUp(email string) (Account, bool, error) {
	f.signInUpCalls = append(f.signInUpCalls, email)
	return f.signInUpAccount, f.signInUpCreated, f.signInUpErr
}

// Roles returns the configured roles for the user.
func (f *fakeIdentity) Roles(userID string) ([]string, error) {
	f.rolesCalls = append(f.rolesCalls, userID)
	return f.rolesByUser[userID], f.rolesErr
}

// AddRole records the role grant.
func (f *fakeIdentity) AddRole(userID, role string) error {
	f.addRoleCalls = append(f.addRoleCalls, addRoleCall{UserID: userID, Role: role})
	return f.addRoleErr
}

// CreateMagicLink returns the configured magic link.
func (f *fakeIdentity) CreateMagicLink(email string) (string, error) {
	f.magicLinkCalls = append(f.magicLinkCalls, email)
	return f.magicLink, f.magicLinkErr
}

// identifierLookup records one FindPractitionerByIdentifier invocation.
type identifierLookup struct {
	System string
	Value  string
}

// fakePractitionerFhirClient is an in-memory PractitionerFhirClient that
// records the lookup order.
type fakePractitionerFhirClient struct {
	byIdentifier    map[string][]fhir_dto.Practitioner
	byEmail         map[string][]fhir_dto.Practitioner
	identifierErr   error
	emailErr        error
	identifierCalls []identifierLookup
	emailCalls      []string
}

// FindPractitionerByIdentifier returns the configured matches for system|value.
func (f *fakePractitionerFhirClient) FindPractitionerByIdentifier(_ context.Context, system, value string) ([]fhir_dto.Practitioner, error) {
	f.identifierCalls = append(f.identifierCalls, identifierLookup{System: system, Value: value})
	if f.identifierErr != nil {
		return nil, f.identifierErr
	}
	return f.byIdentifier[system+"|"+value], nil
}

// FindPractitionerByEmail returns the configured matches for the email.
func (f *fakePractitionerFhirClient) FindPractitionerByEmail(_ context.Context, email string) ([]fhir_dto.Practitioner, error) {
	f.emailCalls = append(f.emailCalls, email)
	if f.emailErr != nil {
		return nil, f.emailErr
	}
	return f.byEmail[email], nil
}

// CreatePractitioner returns the request unchanged.
func (f *fakePractitionerFhirClient) CreatePractitioner(_ context.Context, request *fhir_dto.Practitioner) (*fhir_dto.Practitioner, error) {
	return request, nil
}

// UpdatePractitioner returns the request unchanged.
func (f *fakePractitionerFhirClient) UpdatePractitioner(_ context.Context, request *fhir_dto.Practitioner) (*fhir_dto.Practitioner, error) {
	return request, nil
}

// PatchPractitioner returns the request unchanged.
func (f *fakePractitionerFhirClient) PatchPractitioner(_ context.Context, request *fhir_dto.Practitioner) (*fhir_dto.Practitioner, error) {
	return request, nil
}

// FindPractitionerByID returns no match.
func (f *fakePractitionerFhirClient) FindPractitionerByID(_ context.Context, _ string) (*fhir_dto.Practitioner, error) {
	return nil, nil
}

// FindPractitionerByPhone returns no match.
func (f *fakePractitionerFhirClient) FindPractitionerByPhone(_ context.Context, _ string) ([]fhir_dto.Practitioner, error) {
	return nil, nil
}

// fakePractitionerRoleFhirClient is an in-memory PractitionerRoleFhirClient.
type fakePractitionerRoleFhirClient struct {
	roles                 []fhir_dto.PractitionerRole
	err                   error
	byPractitionerIDCalls []string
	createCalls           []*fhir_dto.PractitionerRole
	searchCalls           []contracts.PractitionerRoleSearchParams
}

// DeletePractitionerRoleByID records nothing and returns the configured error.
func (f *fakePractitionerRoleFhirClient) DeletePractitionerRoleByID(_ context.Context, _ string) error {
	return f.err
}

// FindPractitionerRoleByOrganizationID returns the configured roles.
func (f *fakePractitionerRoleFhirClient) FindPractitionerRoleByOrganizationID(_ context.Context, _ string) ([]fhir_dto.PractitionerRole, error) {
	return f.roles, f.err
}

// FindPractitionerRoleByCustomRequest returns the configured roles.
func (f *fakePractitionerRoleFhirClient) FindPractitionerRoleByCustomRequest(_ context.Context, _ *requests.FindAllCliniciansByClinicID) ([]fhir_dto.PractitionerRole, error) {
	return f.roles, f.err
}

// FindPractitionerRoleByPractitionerID returns the configured roles.
func (f *fakePractitionerRoleFhirClient) FindPractitionerRoleByPractitionerID(_ context.Context, practitionerID string) ([]fhir_dto.PractitionerRole, error) {
	f.byPractitionerIDCalls = append(f.byPractitionerIDCalls, practitionerID)
	return f.roles, f.err
}

// FindPractitionerRoleByPractitionerIDAndOrganizationID returns the configured roles.
func (f *fakePractitionerRoleFhirClient) FindPractitionerRoleByPractitionerIDAndOrganizationID(_ context.Context, _, _ string) ([]fhir_dto.PractitionerRole, error) {
	return f.roles, f.err
}

// CreatePractitionerRoles returns the configured error.
func (f *fakePractitionerRoleFhirClient) CreatePractitionerRoles(_ context.Context, _ interface{}) error {
	return f.err
}

// CreatePractitionerRole records the request and returns it.
func (f *fakePractitionerRoleFhirClient) CreatePractitionerRole(_ context.Context, request *fhir_dto.PractitionerRole) (*fhir_dto.PractitionerRole, error) {
	f.createCalls = append(f.createCalls, request)
	return request, f.err
}

// UpdatePractitionerRole records nothing and returns the request.
func (f *fakePractitionerRoleFhirClient) UpdatePractitionerRole(_ context.Context, request *fhir_dto.PractitionerRole) (*fhir_dto.PractitionerRole, error) {
	return request, f.err
}

// FindPractitionerRoleByPractitionerIDAndName returns the configured roles.
func (f *fakePractitionerRoleFhirClient) FindPractitionerRoleByPractitionerIDAndName(_ context.Context, _ *requests.FindClinicianByClinicianID) ([]fhir_dto.PractitionerRole, error) {
	return f.roles, f.err
}

// FindPractitionerRoleByID returns the first configured role.
func (f *fakePractitionerRoleFhirClient) FindPractitionerRoleByID(_ context.Context, _ string) (*fhir_dto.PractitionerRole, error) {
	if len(f.roles) == 0 {
		return nil, f.err
	}
	return &f.roles[0], f.err
}

// Search records the params and returns the configured roles.
func (f *fakePractitionerRoleFhirClient) Search(_ context.Context, params contracts.PractitionerRoleSearchParams) ([]fhir_dto.PractitionerRole, error) {
	f.searchCalls = append(f.searchCalls, params)
	return f.roles, f.err
}

// identifierOrgLookup records one FindByIdentifier invocation.
type identifierOrgLookup struct {
	System string
	Value  string
}

// fakeOrganizationFhirClient is an in-memory OrganizationFhirClient. The
// mutex guards the maps and call logs so concurrent use cases can share one
// fake store in the idempotency tests.
type fakeOrganizationFhirClient struct {
	mu              sync.Mutex
	byID            map[string]*fhir_dto.Organization
	byIdentifier    map[string][]fhir_dto.Organization
	byIDErr         error
	identifierErr   error
	byIDCalls       []string
	identifierCalls []identifierOrgLookup
	createCalls     []fhir_dto.Organization
	updateCalls     []fhir_dto.Organization
	createdID       string
}

// FindAll returns the configured organizations.
func (f *fakeOrganizationFhirClient) FindAll(_ context.Context, _ string, _ string, _, _ int) ([]fhir_dto.Organization, int, error) {
	return nil, 0, nil
}

// FindOrganizationByID returns the configured organization for the id.
func (f *fakeOrganizationFhirClient) FindOrganizationByID(_ context.Context, organizationID string) (*fhir_dto.Organization, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byIDCalls = append(f.byIDCalls, organizationID)
	if f.byIDErr != nil {
		return nil, f.byIDErr
	}
	return f.byID[organizationID], nil
}

// Update records the upsert and stores the organization by id, mirroring the
// update-as-create behavior of the FHIR server.
func (f *fakeOrganizationFhirClient) Update(_ context.Context, organization fhir_dto.Organization) (*fhir_dto.Organization, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updateCalls = append(f.updateCalls, organization)
	if f.byID == nil {
		f.byID = map[string]*fhir_dto.Organization{}
	}
	stored := organization
	f.byID[organization.ID] = &stored
	return &stored, nil
}

// Create records the created organization and returns it, stamped with the
// configured id when one is set.
func (f *fakeOrganizationFhirClient) Create(_ context.Context, organization fhir_dto.Organization) (*fhir_dto.Organization, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createdID != "" {
		organization.ID = f.createdID
	}
	f.createCalls = append(f.createCalls, organization)
	return &organization, nil
}

// FindByIdentifier returns the configured matches for system|value.
func (f *fakeOrganizationFhirClient) FindByIdentifier(_ context.Context, system, value string) ([]fhir_dto.Organization, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.identifierCalls = append(f.identifierCalls, identifierOrgLookup{System: system, Value: value})
	if f.identifierErr != nil {
		return nil, f.identifierErr
	}
	return f.byIdentifier[system+"|"+value], nil
}

// fakeMagicLinkSender records sent magic links.
type fakeMagicLinkSender struct {
	err   error
	calls []contracts.SendMagicLinkInput
}

// SendMagicLink records the payload and returns the configured error.
func (f *fakeMagicLinkSender) SendMagicLink(_ context.Context, in contracts.SendMagicLinkInput) error {
	f.calls = append(f.calls, in)
	return f.err
}

// fakeAffiliationInitializer records affiliation initialization calls.
type fakeAffiliationInitializer struct {
	output *contracts.ResearcherAffiliationOutput
	err    error
	calls  []contracts.ResearcherAffiliationInput
}

// EnsureResearcherAffiliations records the input and returns the configured output.
func (f *fakeAffiliationInitializer) EnsureResearcherAffiliations(_ context.Context, input contracts.ResearcherAffiliationInput) (*contracts.ResearcherAffiliationOutput, error) {
	f.calls = append(f.calls, input)
	return f.output, f.err
}
