package organizations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/base"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestNewOrganizationFhirClient(t *testing.T) {
	logger := zap.NewNop()
	client := NewOrganizationFhirClient("http://fhir.example.com", logger)
	require.NotNil(t, client)

	// Verify it returns the expected concrete type
	_, ok := client.(*organizationFhirClient)
	assert.True(t, ok, "expected *organizationFhirClient")
}

func TestOrganizationFhirClient_FindOrganizationByID_Error(t *testing.T) {
	logger := zap.NewNop()
	client := NewOrganizationFhirClient("http://nonexistent.example.com", logger)

	ctx := context.Background()
	_, err := client.FindOrganizationByID(ctx, "org-1")
	assert.Error(t, err)
}

func TestOrganizationFhirClient_Update_Error(t *testing.T) {
	logger := zap.NewNop()
	client := NewOrganizationFhirClient("http://nonexistent.example.com", logger)

	ctx := context.Background()
	_, err := client.Update(ctx, fhir_dto.Organization{ID: "org-1"})
	assert.Error(t, err)
}

func TestOrganizationFhirClient_FindAll_Error(t *testing.T) {
	logger := zap.NewNop()
	client := NewOrganizationFhirClient("http://nonexistent.example.com", logger)

	ctx := context.Background()
	_, _, err := client.FindAll(ctx, "test", "paged", 1, 10)
	assert.Error(t, err)
}

func TestOrganizationFhirClient_FindAll_BuildsWellFormedURL(t *testing.T) {
	tests := []struct {
		name       string
		nameFilter string
		fetchType  string
		page       int
		pageSize   int
		wantQuery  url.Values
	}{
		{
			name:       "paged without name filter",
			nameFilter: "",
			fetchType:  constvars.FhirFetchResourceTypePaged,
			page:       1,
			pageSize:   10,
			wantQuery:  url.Values{"_count": {"10"}, "page": {"1"}},
		},
		{
			name:       "paged with escaped name filter",
			nameFilter: "Acme & Co / Klinik",
			fetchType:  constvars.FhirFetchResourceTypePaged,
			page:       2,
			pageSize:   5,
			wantQuery: url.Values{
				"_count":        {"5"},
				"page":          {"2"},
				"name:contains": {"Acme & Co / Klinik"},
			},
		},
		{
			name:       "unpaged without name filter",
			nameFilter: "",
			fetchType:  "all",
			wantQuery:  url.Values{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotRawQuery string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotRawQuery = r.URL.RawQuery
				w.Header().Set("Content-Type", "application/fhir+json")
				_, _ = w.Write([]byte(`{"total":0,"entry":[]}`))
			}))
			defer server.Close()

			client := &organizationFhirClient{
				ResourceClient: base.New(server.URL+"/", constvars.ResourceOrganization, zap.NewNop()),
			}

			_, _, err := client.FindAll(context.Background(), tc.nameFilter, tc.fetchType, tc.page, tc.pageSize)
			require.NoError(t, err)

			wantEncoded := tc.wantQuery.Encode()
			assert.Equal(t, wantEncoded, gotRawQuery)
			assert.NotContains(t, gotRawQuery, "&?")
			assert.False(t, len(gotRawQuery) > 0 && gotRawQuery[0] == '&')

			parsed, err := url.ParseQuery(gotRawQuery)
			require.NoError(t, err)
			assert.Equal(t, tc.nameFilter, parsed.Get("name:contains"))
		})
	}
}

func TestOrganizationFhirClient_FindByIdentifier(t *testing.T) {
	tests := []struct {
		name      string
		system    string
		value     string
		bundle    string
		wantQuery string
		wantIDs   []string
	}{
		{
			name:      "matches returned",
			system:    "https://ror.org",
			value:     "abc123",
			wantQuery: "https://ror.org|abc123",
			bundle:    `{"total":2,"entry":[{"resource":{"resourceType":"Organization","id":"org-1","name":"Acme"}},{"resource":{"resourceType":"Organization","id":"org-2","name":"Beta"}}]}`,
			wantIDs:   []string{"org-1", "org-2"},
		},
		{
			name:      "no match returns empty slice",
			system:    "https://ror.org",
			value:     "missing",
			wantQuery: "https://ror.org|missing",
			bundle:    `{"total":0,"entry":[]}`,
			wantIDs:   []string{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotMethod, gotPath, gotQuery string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod = r.Method
				gotPath = r.URL.Path
				gotQuery = r.URL.Query().Get("identifier")
				w.Header().Set("Content-Type", "application/fhir+json")
				_, _ = w.Write([]byte(tc.bundle))
			}))
			defer server.Close()

			client := &organizationFhirClient{
				ResourceClient: base.New(server.URL+"/", constvars.ResourceOrganization, zap.NewNop()),
			}

			orgs, err := client.FindByIdentifier(context.Background(), tc.system, tc.value)
			require.NoError(t, err)

			assert.Equal(t, http.MethodGet, gotMethod)
			assert.Equal(t, "/"+constvars.ResourceOrganization, gotPath)
			assert.Equal(t, tc.wantQuery, gotQuery)
			require.NotNil(t, orgs)
			require.Len(t, orgs, len(tc.wantIDs))
			for i, wantID := range tc.wantIDs {
				assert.Equal(t, wantID, orgs[i].ID)
			}
		})
	}
}

func TestOrganizationFhirClient_Create(t *testing.T) {
	var gotMethod, gotPath string
	var gotBody fhir_dto.Organization
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&gotBody))
		w.Header().Set("Content-Type", "application/fhir+json")
		_, _ = w.Write([]byte(`{"resourceType":"Organization","id":"org-1","name":"Acme"}`))
	}))
	defer server.Close()

	client := &organizationFhirClient{
		ResourceClient: base.New(server.URL+"/", constvars.ResourceOrganization, zap.NewNop()),
	}

	created, err := client.Create(context.Background(), fhir_dto.Organization{Name: "Acme", Active: true})
	require.NoError(t, err)
	require.NotNil(t, created)

	assert.Equal(t, http.MethodPost, gotMethod)
	assert.Contains(t, gotPath, constvars.ResourceOrganization)
	assert.Equal(t, "Acme", gotBody.Name)
	assert.True(t, gotBody.Active)
	assert.Equal(t, "org-1", created.ID)
	assert.Equal(t, "Acme", created.Name)
}
