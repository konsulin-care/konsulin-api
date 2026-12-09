package api

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/ownership"
	"github.com/konsulin-care/konsulin-api/internal/testkit"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// policyFile is the repository-relative Casbin policy the router loads.
	policyFile = "resources/rbac_policy.csv"
	// fhirPrefix prefixes every proxied FHIR path.
	fhirPrefix = "/fhir/"
	// defaultPatientRef and defaultPractitionerRef are the harness FHIR
	// identities mapped from the fake session user ids.
	defaultPatientRef      = "Patient/patient-1"
	defaultPractitionerRef = "Practitioner/practitioner-1"
)

// matrixMethods are the HTTP verbs exercised for every FHIR resource.
var matrixMethods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete}

// policyRow is one parsed "p, <Role>, <METHOD>, <path>" policy line.
type policyRow struct {
	role   string
	method string
	path   string
}

// matrixIdentity is one caller in the matrix: the registered fake session, the
// role the Casbin policy is evaluated with and the FHIR reference it owns.
type matrixIdentity struct {
	name         string
	header       string
	policyRole   string
	ownRef       string
	fhirIdentity bool
	options      []harness.Option
}

// TestRBACPolicyMatrix asserts the HTTP authorization decision of every
// identity on every FHIR resource and method against resources/rbac_policy.csv.
// Allowed requests must reach the fake Blaze server; denied requests must get
// 401/403 and leave the fake Blaze untouched. Catalog resources kept public by
// the ownership spec stay readable for every caller on GET.
func TestRBACPolicyMatrix(t *testing.T) {
	t.Parallel()
	harness.Scenario(t,
		"the HTTP authorization decision of every identity on every FHIR resource and method matches resources/rbac_policy.csv",
		"allowed requests are not 401/403 and reach the fake Blaze | denied requests are 401/403 and leave the fake Blaze untouched | catalog resources kept public stay readable on GET")

	rows := loadPolicyRows(t)
	allowed := indexPolicy(rows)
	resources := policyFHIRResources(rows)

	for _, identity := range matrixIdentities() {
		identity := identity
		t.Run(identity.name, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, identity.name,
				fmt.Sprintf("every FHIR resource and method decision for identity %q matches %s", identity.name, policyFile))
			app := harness.NewApp(t, identity.options...)
			runMatrix(t, app, identity, allowed, resources)
		})
	}
}

// loadPolicyRows parses the Casbin CSV policy file.
// Parameters: t is the owning test.
// Returns: every parsed policy row.
func loadPolicyRows(t *testing.T) []policyRow {
	t.Helper()
	file, err := os.Open(filepath.Join(repoRoot(t), policyFile))
	require.NoError(t, err)
	defer func() { require.NoError(t, file.Close()) }()
	records, err := csv.NewReader(file).ReadAll()
	require.NoError(t, err)
	rows := make([]policyRow, 0, len(records))
	for _, record := range records {
		if len(record) < 4 || strings.TrimSpace(record[0]) != "p" {
			continue
		}
		rows = append(rows, policyRow{
			role:   strings.TrimSpace(record[1]),
			method: strings.ToUpper(strings.TrimSpace(record[2])),
			path:   strings.TrimSpace(record[3]),
		})
	}
	require.NotEmpty(t, rows, "policy file %s has no p rows", policyFile)
	return rows
}

// indexPolicy keys every policy row as "role METHOD path".
// Parameters: rows are the parsed policy rows.
// Returns: the lookup set.
func indexPolicy(rows []policyRow) map[string]struct{} {
	allowed := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		allowed[policyKey(row.role, row.method, row.path)] = struct{}{}
	}
	return allowed
}

// policyKey builds the policy lookup key.
// Parameters: role is the Casbin role, method the HTTP verb, path the policy path.
// Returns: the key.
func policyKey(role, method, path string) string {
	return role + " " + strings.ToUpper(method) + " " + path
}

// policyFHIRResources collects the single-segment resources the policy lists
// under /fhir. Nested endpoints such as /fhir/metadata operations and
// /fhir/Organization/archetype are covered by their own contract tests.
// Parameters: rows are the parsed policy rows.
// Returns: the sorted resource names.
func policyFHIRResources(rows []policyRow) []string {
	seen := map[string]struct{}{}
	for _, row := range rows {
		if !strings.HasPrefix(row.path, fhirPrefix) {
			continue
		}
		rest := strings.TrimPrefix(row.path, fhirPrefix)
		if rest == "" || strings.Contains(rest, "/") {
			continue
		}
		seen[rest] = struct{}{}
	}
	resources := make([]string, 0, len(seen))
	for resource := range seen {
		resources = append(resources, resource)
	}
	sort.Strings(resources)
	return resources
}

// runMatrix sends one request per resource and method through the shared app.
// Parameters: t is the owning test, app the booted stack, identity the caller,
// allowed the policy index and resources the FHIR resources to cover.
func runMatrix(t *testing.T, app *harness.App, identity matrixIdentity, allowed map[string]struct{}, resources []string) {
	t.Helper()
	for _, resource := range resources {
		resource := resource
		policyPath := fhirPrefix + resource
		for _, method := range matrixMethods {
			method := method
			t.Run(resource+"/"+method, func(t *testing.T) {
				want := matrixAllows(allowed, identity.policyRole, method, policyPath, resource)
				ownershipGated := ownershipGatedWrite(identity.policyRole, resource, method)
				decision := "denied: 401 or 403 and the fake Blaze stays untouched"
				switch {
				case ownershipGated:
					want = false
					decision = "denied by the ResearchStudy ownership rules: 403 and the fake Blaze stays untouched"
				case want:
					decision = "allowed: no 401 or 403 and the request reaches the fake Blaze"
				}
				harness.Scenario(t, identity.name+" "+method+" "+policyPath,
					fmt.Sprintf("identity %q is %s on %s %s", identity.name, decision, method, policyPath))
				target := matrixTarget(resource, method, identity)
				app.Blaze.ResetRequests()
				status, _, body := app.As(identity.policyRole).
					WithHeader(testkit.IdentityHeader, identity.header).
					Do(method, target, nil)
				recorded := app.Blaze.Requests()
				if want {
					assert.NotEqual(t, http.StatusUnauthorized, status, "%s %s: %v", method, target, body)
					assert.NotEqual(t, http.StatusForbidden, status, "%s %s: %v", method, target, body)
					assert.NotEmpty(t, recorded, "%s %s must reach the fake Blaze", method, target)
					return
				}
				if ownershipGated {
					assert.Equal(t, http.StatusForbidden, status, "%s %s must be ownership-denied, body: %v", method, target, body)
					assert.Empty(t, recorded, "%s %s must not reach the fake Blaze", method, target)
					return
				}
				assert.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, status,
					"%s %s must be denied, body: %v", method, target, body)
				assert.Empty(t, recorded, "%s %s must not reach the fake Blaze", method, target)
			})
		}
	}
}

// ownershipGatedWrite reports whether the ownership engine denies a write the
// policy allows because the request cannot prove the study's principal
// investigator. The matrix sends body-less writes and updates without a study
// id, so a Researcher create or update of a ResearchStudy is rejected before the
// request reaches Blaze.
// Parameters: role is the Casbin role; resource the FHIR resource; method the verb.
// Returns: true for the ownership-gated ResearchStudy writes.
func ownershipGatedWrite(role, resource, method string) bool {
	return role == constvars.KonsulinRoleResearcher && resource == constvars.ResourceResearchStudy &&
		(method == http.MethodPost || method == http.MethodPut)
}

// matrixAllows reports the expected decision: the policy row grants the role
// the method on the path, or the ownership spec keeps the resource publicly
// readable on GET.
func matrixAllows(allowed map[string]struct{}, role, method, path, resource string) bool {
	if _, ok := allowed[policyKey(role, method, path)]; ok {
		return true
	}
	if method != http.MethodGet {
		return false
	}
	rule, ok := ownership.Rule(resource)
	return ok && (rule.Scope == ownership.ScopePublic || rule.Scope == ownership.ScopeDirectory)
}

// matrixTarget builds a request target that satisfies the ownership engine for
// an allowed call, so policy-allowed requests reach the fake Blaze.
// Parameters: resource is the FHIR resource, method the verb, identity the caller.
// Returns: the request target.
func matrixTarget(resource, method string, identity matrixIdentity) string {
	base := fhirPrefix + resource
	if !identity.fhirIdentity {
		if method == http.MethodDelete && resource == constvars.ResourcePatient {
			return base + pathID(identity.ownRef)
		}
		return base
	}
	if method == http.MethodPut || method == http.MethodDelete {
		if resource == constvars.ResourcePatient || resource == constvars.ResourcePractitioner {
			return base + pathID(identity.ownRef)
		}
	}
	if method == http.MethodPut {
		if query := ownershipQuery(resource, identity); query != "" {
			return base + "?" + query
		}
	}
	return base
}

// pathID extracts the escaped FHIR id from an owned reference.
func pathID(ref string) string {
	if idx := strings.Index(ref, "/"); idx >= 0 {
		return "/" + ref[idx+1:]
	}
	return ""
}

// ownershipQuery builds the query that proves the caller owns the target for a
// collection-level PUT, mirroring the ownership engine's mutating scope rules.
// Parameters: resource is the FHIR resource, identity the caller.
// Returns: the raw query string, or "" when no scope is required.
func ownershipQuery(resource string, identity matrixIdentity) string {
	if resource == constvars.ResourceQuestionnaireResponse {
		if identity.policyRole == constvars.KonsulinRolePatient {
			return "patient=" + url.QueryEscape(identity.ownRef)
		}
		return "identifier=rbac-matrix"
	}
	if resource == constvars.ResourceCommunication {
		return "sender=" + url.QueryEscape(identity.ownRef)
	}
	rule, ok := ownership.Rule(resource)
	if !ok || len(rule.SearchParams) == 0 {
		return ""
	}
	return rule.SearchParams[0] + "=" + url.QueryEscape(identity.ownRef)
}

// matrixIdentities returns the eight callers: anonymous (no credential),
// invalid session, and the six RBAC roles.
// Returns: the identity table.
func matrixIdentities() []matrixIdentity {
	return []matrixIdentity{
		{name: "no credential", policyRole: constvars.KonsulinRoleGuest},
		{name: "invalid session", header: "invalid-session", policyRole: constvars.KonsulinRoleGuest},
		{name: "Guest", header: constvars.KonsulinRoleGuest, policyRole: constvars.KonsulinRoleGuest},
		{
			name: "Patient", header: constvars.KonsulinRolePatient, policyRole: constvars.KonsulinRolePatient,
			ownRef: defaultPatientRef, fhirIdentity: true,
		},
		{
			name: "Practitioner", header: constvars.KonsulinRolePractitioner, policyRole: constvars.KonsulinRolePractitioner,
			ownRef: defaultPractitionerRef, fhirIdentity: true,
		},
		fhirIdentity(constvars.KonsulinRoleClinicAdmin, "clinic-admin-user"),
		fhirIdentity(constvars.KonsulinRoleResearcher, "researcher-user"),
		sessionIdentity(constvars.KonsulinRoleSuperadmin, "superadmin-user"),
	}
}

// fhirIdentity builds a single-role identity backed by a Practitioner resource.
// Parameters: role is the role name, uid the SuperTokens user id.
// Returns: the matrix identity.
func fhirIdentity(role, uid string) matrixIdentity {
	return matrixIdentity{
		name: role, header: role, policyRole: role,
		ownRef: defaultPractitionerRef, fhirIdentity: true,
		options: []harness.Option{
			harness.WithIdentity(role, testkit.Identity{UserID: uid, Roles: []string{role}, ActiveRole: role}),
			harness.WithPractitionerID(uid, "practitioner-1"),
		},
	}
}

// sessionIdentity builds a single-role identity without a FHIR resource.
// Parameters: role is the role name, uid the SuperTokens user id.
// Returns: the matrix identity.
func sessionIdentity(role, uid string) matrixIdentity {
	return matrixIdentity{
		name: role, header: role, policyRole: role,
		options: []harness.Option{
			harness.WithIdentity(role, testkit.Identity{UserID: uid, Roles: []string{role}, ActiveRole: role}),
		},
	}
}
