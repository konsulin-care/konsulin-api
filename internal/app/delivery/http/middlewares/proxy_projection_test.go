package middlewares

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/ownership"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// projectionPractitioner is a full Practitioner used by the projection tests.
const projectionPractitioner = `{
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

// projectionResponse builds the minimal response shape filterFHIRResponse reads.
func projectionResponse() *http.Response {
	return &http.Response{
		Request: &http.Request{Method: http.MethodGet, URL: &url.URL{Path: "/fhir/PractitionerRole"}},
		Header:  http.Header{},
	}
}

// projectionResource decodes one resource from a projected Bundle.
func projectionResource(t *testing.T, body []byte, resourceType string) map[string]any {
	t.Helper()
	var bundle Bundle
	require.NoError(t, json.Unmarshal(body, &bundle))
	for _, entry := range bundle.Entry {
		var resource map[string]any
		require.NoError(t, json.Unmarshal(entry.Resource, &resource))
		if resource["resourceType"] == resourceType {
			return resource
		}
	}
	t.Fatalf("bundle has no %s resource", resourceType)
	return nil
}

// TestFilterFHIRResponse_GuestIncludeReduced is the T2 assertion that a Guest
// request with no FHIR identity projects included Practitioner entries.
func TestFilterFHIRResponse_GuestIncludeReduced(t *testing.T) {
	body := []byte(`{"resourceType":"Bundle","type":"searchset","entry":[` +
		`{"resource":{"resourceType":"PractitionerRole","id":"role-1"}},` +
		`{"resource":` + projectionPractitioner + `}]}`)
	ctx := context.WithValue(context.Background(), keyRoles, []string{constvars.KonsulinRoleGuest})
	ctx = context.WithValue(ctx, keyFHIRRole, constvars.KonsulinRoleGuest)
	ctx = context.WithValue(ctx, keyFHIRID, "")

	mw := &Middlewares{Log: zap.NewNop()}
	out, _, mutated, err := mw.filterFHIRResponse(ctx, projectionResponse(), body)
	require.NoError(t, err)
	require.True(t, mutated, "the Guest include must be projected")

	practitioner := projectionResource(t, out, constvars.ResourcePractitioner)
	for _, field := range []string{"active", "telecom", "address", "birthDate", "identifier"} {
		assert.NotContains(t, practitioner, field, "Guest must not see %q", field)
	}
	assert.Contains(t, practitioner, "name", "Guest must keep the public name")
	assert.Contains(t, practitioner, "photo", "Guest must keep the public photo")
}

// TestApplyPublicFieldProjection_OwnerFull is the T2 assertion that an owner
// response is left untouched.
func TestApplyPublicFieldProjection_OwnerFull(t *testing.T) {
	oc := ownership.NewContext()
	oc.AddPractitionerID("prac-1")

	out, changed := applyPublicFieldProjection([]byte(projectionPractitioner), oc)
	assert.False(t, changed)
	assert.Equal(t, []byte(projectionPractitioner), out)
}

// TestApplyPublicFieldProjection_BundleOnlyPractitioner is the T2 assertion
// that Bundle projection touches only Practitioner entries.
func TestApplyPublicFieldProjection_BundleOnlyPractitioner(t *testing.T) {
	body := []byte(`{"resourceType":"Bundle","type":"searchset","entry":[` +
		`{"resource":` + projectionPractitioner + `},` +
		`{"resource":{"resourceType":"Organization","id":"org-1","name":"Clinic","telecom":[{"value":"x"}]}}]}`)

	out, changed := applyPublicFieldProjection(body, ownership.NewContext())
	require.True(t, changed)

	practitioner := projectionResource(t, out, constvars.ResourcePractitioner)
	assert.NotContains(t, practitioner, "telecom", "Practitioner private fields must be dropped")
	organization := projectionResource(t, out, constvars.ResourceOrganization)
	assert.Equal(t, "Clinic", organization["name"], "non-Practitioner resources must be untouched")
	assert.Contains(t, organization, "telecom", "non-Practitioner resources must keep every field")
}
