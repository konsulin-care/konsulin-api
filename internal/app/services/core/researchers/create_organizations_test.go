package researchers

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// sequentialOrganizationFhirClient returns a fresh server-assigned id for every
// Create call, so the tests can prove that user-added organizations are never
// deduplicated.
type sequentialOrganizationFhirClient struct {
	*fakeOrganizationFhirClient
	mu      sync.Mutex
	nextID  int
	created []string
}

// Create records the request and stamps it with a fresh sequential id.
func (f *sequentialOrganizationFhirClient) Create(_ context.Context, organization fhir_dto.Organization) (*fhir_dto.Organization, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	organization.ID = fmt.Sprintf("server-%d", f.nextID)
	f.created = append(f.created, organization.ID)
	return &organization, nil
}

// newCreateTestUsecase builds a use case over the supplied organization client
// and returns the captured log observer.
func newCreateTestUsecase(client *sequentialOrganizationFhirClient) (*Usecase, *observer.ObservedLogs) {
	core, logs := observer.New(zap.InfoLevel)
	return NewUsecase(Deps{Organizations: client, Log: zap.New(core)}), logs
}

// TestCreateOrganizationsResolvesRORDeterministically covers the first
// assertion: a rorId entry is resolved under its client key to the
// deterministic Organization/ror-<rorid> id.
func TestCreateOrganizationsResolvesRORDeterministically(t *testing.T) {
	client := &sequentialOrganizationFhirClient{
		fakeOrganizationFhirClient: &fakeOrganizationFhirClient{
			byIdentifier: map[string][]fhir_dto.Organization{},
		},
	}
	uc, _ := newCreateTestUsecase(client)

	result, err := uc.CreateOrganizations(context.Background(), []OrganizationCreateInput{{
		Key:   "ror:02mhbdp94",
		RorID: "02MHBDp94",
		Name:  "Example University",
	}})

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "ror-02mhbdp94", result.Resolved["ror:02mhbdp94"])
	assert.Empty(t, client.created, "a ROR organization must not be POST-created")
	require.Len(t, client.updateCalls, 1)
}

// TestCreateOrganizationsAlwaysCreatesManualEntries covers the second
// assertion: a user-added entry without a rorId is created with a fresh
// server-assigned id on every call, so the same payload twice yields two ids.
func TestCreateOrganizationsAlwaysCreatesManualEntries(t *testing.T) {
	client := &sequentialOrganizationFhirClient{
		fakeOrganizationFhirClient: &fakeOrganizationFhirClient{
			byIdentifier: map[string][]fhir_dto.Organization{},
		},
	}
	uc, _ := newCreateTestUsecase(client)
	input := []OrganizationCreateInput{{Key: "manual:1", Name: "Example Clinic"}}

	first, err := uc.CreateOrganizations(context.Background(), input)
	require.NoError(t, err)
	second, err := uc.CreateOrganizations(context.Background(), input)
	require.NoError(t, err)

	firstID := first.Resolved["manual:1"]
	secondID := second.Resolved["manual:1"]
	require.NotEmpty(t, firstID)
	require.NotEmpty(t, secondID)
	assert.NotEqual(t, firstID, secondID)
	assert.Equal(t, []string{firstID, secondID}, client.created)
}

// TestCreateOrganizationsLogsResolvedIds covers the third assertion: each
// resolved organization id is logged with its client key.
func TestCreateOrganizationsLogsResolvedIds(t *testing.T) {
	client := &sequentialOrganizationFhirClient{
		fakeOrganizationFhirClient: &fakeOrganizationFhirClient{
			byIdentifier: map[string][]fhir_dto.Organization{},
		},
	}
	uc, logs := newCreateTestUsecase(client)

	result, err := uc.CreateOrganizations(context.Background(), []OrganizationCreateInput{
		{Key: "ror:02mhbdp94", RorID: "02mhbdp94", Name: "Example University"},
		{Key: "manual:1", Name: "Example Clinic"},
	})
	require.NoError(t, err)

	entries := logs.FilterMessage("study party organization resolved").All()
	require.Len(t, entries, 2)
	for _, entry := range entries {
		key := entry.ContextMap()["key"]
		organizationID := entry.ContextMap()["organizationId"]
		require.NotEmpty(t, key)
		require.NotEmpty(t, organizationID)
		assert.Equal(t, result.Resolved[key.(string)], organizationID)
	}
}
