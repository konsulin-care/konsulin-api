package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

// captureTimeout bounds every replay request against the live Blaze container.
const captureTimeout = 60 * time.Second

// captureFHIRContentType is the media type the golden files record.
const captureFHIRContentType = "application/fhir+json"

// goldenRelDir is the repo-relative directory holding the capture goldens.
const goldenRelDir = "internal/testkit/blazefake/testdata/golden"

// capabilityRelPath is the repo-relative CapabilityStatement the cases validate
// themselves against.
const capabilityRelPath = "internal/testkit/blazefake/testdata/capability.json"

// updateGolden regenerates the four golden files from real Blaze responses.
var updateGolden = flag.Bool("update", false, "regenerate golden files from real Blaze responses")

// goldenGroups lists the golden files replayed in order.
var goldenGroups = []string{"read-miss", "search", "create", "transaction"}

// goldenFile is the on-disk shape of one golden case group.
type goldenFile struct {
	Group string       `json:"group"`
	Cases []goldenCase `json:"cases"`
}

// goldenCase is one replayable HTTP exchange with its recorded expectation.
type goldenCase struct {
	Name       string          `json:"name"`
	Request    goldenRequest   `json:"request"`
	Capability *goldenDeclared `json:"capability,omitempty"`
	Verify     *goldenVerify   `json:"verify,omitempty"`
	Expected   goldenExpected  `json:"expected"`
}

// goldenRequest is the request replayed against Blaze. Body is raw request text
// so malformed payloads can be stored verbatim.
type goldenRequest struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Body   string `json:"body,omitempty"`
}

// goldenDeclared names the capability entries a case depends on.
type goldenDeclared struct {
	ResourceType string   `json:"resourceType"`
	SearchParams []string `json:"searchParams,omitempty"`
}

// goldenVerify is an extra request proving a transaction rolled back.
type goldenVerify struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Status int    `json:"status"`
}

// goldenExpected is the captured response shape stored in the golden file.
type goldenExpected struct {
	Status        int            `json:"status"`
	ContentType   string         `json:"contentType"`
	ResourceType  string         `json:"resourceType"`
	Outcome       *goldenOutcome `json:"outcome,omitempty"`
	Headers       *goldenHeaders `json:"headers,omitempty"`
	MetaVersionID string         `json:"metaVersionId,omitempty"`
}

// goldenOutcome is the OperationOutcome shape: severities, codes and
// normalized diagnostics.
type goldenOutcome struct {
	Severities  []string `json:"severities"`
	Codes       []string `json:"codes"`
	Diagnostics []string `json:"diagnostics"`
}

// goldenHeaders records the normalized create response headers.
type goldenHeaders struct {
	Location string `json:"location,omitempty"`
	ETag     string `json:"etag,omitempty"`
}

// idPlaceholder, versionPlaceholder and numberPlaceholder normalize the
// run-specific parts of a captured response.
const (
	idPlaceholder      = "<id>"
	versionPlaceholder = "<version>"
)

var (
	historyVersionPattern = regexp.MustCompile(`_history/[0-9]+`)
	etagVersionPattern    = regexp.MustCompile(`"[0-9]+"`)
)

// TestCaptureReplay replays the golden case set against the live Blaze
// container, diffing status, content type, resource type and OperationOutcome
// shape. With -update it rewrites the goldens from the live responses.
func TestCaptureReplay(t *testing.T) {
	scenario(t, "golden capture replay",
		"every recorded golden exchange replays against live Blaze with matching status, content type, "+
			"resource type, OperationOutcome shape and headers, and only capability entries declared in "+
			"the CapabilityStatement are exercised")
	s := requireStack(t)
	declared := loadCaptureCapability(t)
	client := &http.Client{Timeout: captureTimeout}

	for _, group := range goldenGroups {
		file := loadGoldenFile(t, group)
		validateCapabilityClaims(t, declared, group, file)
		for i := range file.Cases {
			c := &file.Cases[i]
			t.Run(group+"/"+c.Name, func(t *testing.T) {
				got := replayGoldenCase(t, client, s.fhirURL, c)
				if *updateGolden {
					c.Expected = got
					return
				}
				if diff := compareExpected(c.Expected, got); diff != "" {
					t.Fatalf("golden mismatch for %s/%s: %s\n got: %s\nwant: %s",
						group, c.Name, diff, jsonText(got), jsonText(c.Expected))
				}
			})
		}
		if *updateGolden {
			writeGoldenFile(t, group, file)
		}
	}
}

// replayGoldenCase substitutes fresh identifiers, issues the request against
// Blaze and returns the normalized response shape. Any Verify request is run
// and its status asserted before the shape is returned.
func replayGoldenCase(t *testing.T, client *http.Client, base string, c *goldenCase) goldenExpected {
	t.Helper()
	ids := []string{newCaptureID(), newCaptureID()}
	path := substituteIDs(c.Request.Path, ids)
	body := []byte(substituteIDs(c.Request.Body, ids))

	resp, raw := doCaptureRequest(t, client, c.Request.Method, joinCaptureURL(base, path), body)
	got := captureExpected(t, resp, raw, ids)

	if c.Verify != nil {
		verifyPath := substituteIDs(c.Verify.Path, ids)
		verifyResp, _ := doCaptureRequest(t, client, c.Verify.Method, joinCaptureURL(base, verifyPath), nil)
		if verifyResp.StatusCode != c.Verify.Status {
			t.Fatalf("verify %s %s = %d, want %d", c.Verify.Method, c.Verify.Path,
				verifyResp.StatusCode, c.Verify.Status)
		}
	}
	return got
}

// doCaptureRequest sends one request and returns the response plus its body.
func doCaptureRequest(t *testing.T, client *http.Client, method, target string, body []byte) (*http.Response, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), captureTimeout)
	defer cancel()

	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, target, err)
	}
	req.Header.Set("Content-Type", captureFHIRContentType)
	req.Header.Set("Accept", captureFHIRContentType)

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s body: %v", method, target, err)
	}
	return resp, raw
}

// captureExpected reduces a live response to the golden shape.
func captureExpected(t *testing.T, resp *http.Response, raw []byte, ids []string) goldenExpected {
	t.Helper()
	got := goldenExpected{
		Status:      resp.StatusCode,
		ContentType: strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type"))),
	}

	var document map[string]any
	if err := json.Unmarshal(raw, &document); err == nil {
		got.ResourceType, _ = document["resourceType"].(string)
		if got.ResourceType == "OperationOutcome" {
			got.Outcome = captureOutcome(t, document, ids)
		}
		if meta, ok := document["meta"].(map[string]any); ok {
			if version, ok := meta["versionId"].(string); ok && version != "" {
				got.MetaVersionID = versionPlaceholder
			}
		}
	}

	location := normalizeLocation(resp.Header.Get("Location"), ids)
	etag := normalizeETag(resp.Header.Get("ETag"))
	if location != "" || etag != "" {
		got.Headers = &goldenHeaders{Location: location, ETag: etag}
	}
	return got
}

// captureOutcome extracts the severity/code list and normalized diagnostics of
// an OperationOutcome document.
func captureOutcome(t *testing.T, document map[string]any, ids []string) *goldenOutcome {
	t.Helper()
	outcome := &goldenOutcome{Severities: []string{}, Codes: []string{}, Diagnostics: []string{}}
	issues, _ := document["issue"].([]any)
	for _, entry := range issues {
		issue, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if severity, ok := issue["severity"].(string); ok {
			outcome.Severities = append(outcome.Severities, severity)
		}
		if code, ok := issue["code"].(string); ok {
			outcome.Codes = append(outcome.Codes, code)
		}
		outcome.Diagnostics = append(outcome.Diagnostics, diagnosticsShape(issue, ids))
	}
	return outcome
}

// diagnosticsShape records whether an issue carries diagnostics without
// pinning the vendor wording, which differs between Blaze versions. When the
// text is present it is kept verbatim so -update still documents it.
func diagnosticsShape(issue map[string]any, ids []string) string {
	diagnostics, _ := issue["diagnostics"].(string)
	if strings.TrimSpace(diagnostics) == "" {
		return ""
	}
	substituted := maskIDs(diagnostics, ids)
	if strings.TrimSpace(substituted) == "" {
		return ""
	}
	return diagnosticsPresentMarker
}

// diagnosticsPresentMarker marks a non-empty diagnostics field.
const diagnosticsPresentMarker = "<present>"

// compareExpected diffs a captured response against the stored golden. Empty
// outcome fields are treated as "not asserted" so the goldens can record only
// the shape that is stable across Blaze versions.
func compareExpected(want, got goldenExpected) string {
	if want.Status != got.Status {
		return fmt.Sprintf("status %d, want %d", got.Status, want.Status)
	}
	if !strings.EqualFold(want.ContentType, got.ContentType) {
		return fmt.Sprintf("contentType %q, want %q", got.ContentType, want.ContentType)
	}
	if want.ResourceType != got.ResourceType {
		return fmt.Sprintf("resourceType %q, want %q", got.ResourceType, want.ResourceType)
	}
	if diff := compareOutcome(want.Outcome, got.Outcome); diff != "" {
		return diff
	}
	if diff := compareHeaders(want.Headers, got.Headers); diff != "" {
		return diff
	}
	if want.MetaVersionID != "" && want.MetaVersionID != got.MetaVersionID {
		return fmt.Sprintf("meta.versionId %q, want %q", got.MetaVersionID, want.MetaVersionID)
	}
	return ""
}

// compareOutcome diffs the OperationOutcome shape, skipping unset fields.
func compareOutcome(want, got *goldenOutcome) string {
	if want == nil || got == nil {
		if want != got {
			return fmt.Sprintf("outcome %s, want %s", jsonText(got), jsonText(want))
		}
		return ""
	}
	if len(want.Severities) > 0 && !reflect.DeepEqual(want.Severities, got.Severities) {
		return fmt.Sprintf("outcome severities %v, want %v", got.Severities, want.Severities)
	}
	if len(want.Codes) > 0 && !reflect.DeepEqual(want.Codes, got.Codes) {
		return fmt.Sprintf("outcome codes %v, want %v", got.Codes, want.Codes)
	}
	if len(want.Diagnostics) > 0 && !reflect.DeepEqual(want.Diagnostics, got.Diagnostics) {
		return fmt.Sprintf("outcome diagnostics %v, want %v", got.Diagnostics, want.Diagnostics)
	}
	return ""
}

// compareHeaders diffs the normalized Location and ETag headers.
func compareHeaders(want, got *goldenHeaders) string {
	if want == nil || got == nil {
		if want != got {
			return fmt.Sprintf("headers %s, want %s", jsonText(got), jsonText(want))
		}
		return ""
	}
	if want.Location != "" && want.Location != got.Location {
		return fmt.Sprintf("location %q, want %q", got.Location, want.Location)
	}
	if want.ETag != "" && want.ETag != got.ETag {
		return fmt.Sprintf("etag %q, want %q", got.ETag, want.ETag)
	}
	return ""
}

// normalizeLocation reduces a Location header to a stable path template.
func normalizeLocation(location string, ids []string) string {
	if location == "" {
		return ""
	}
	if parsed, err := url.Parse(location); err == nil && parsed.Path != "" {
		location = parsed.Path
	}
	location = maskIDs(location, ids)
	return historyVersionPattern.ReplaceAllString(location, "_history/"+versionPlaceholder)
}

// normalizeETag reduces an ETag header to a stable version template.
func normalizeETag(etag string) string {
	if etag == "" {
		return ""
	}
	return etagVersionPattern.ReplaceAllString(etag, `"`+versionPlaceholder+`"`)
}

// substituteIDs replaces the generated identifiers in a template string.
func substituteIDs(value string, ids []string) string {
	value = strings.ReplaceAll(value, "{{uuid}}", ids[0])
	return strings.ReplaceAll(value, "{{uuid2}}", ids[1])
}

// maskIDs replaces the generated identifiers with the golden placeholder.
func maskIDs(value string, ids []string) string {
	for _, id := range ids {
		value = strings.ReplaceAll(value, id, idPlaceholder)
	}
	return value
}

// joinCaptureURL joins the Blaze base URL with a case path.
func joinCaptureURL(base, path string) string {
	return strings.TrimSuffix(base, "/") + "/" + strings.TrimPrefix(path, "/")
}

// newCaptureID returns a random RFC 4122 formatted identifier.
func newCaptureID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Sprintf("e2e: generate id: %v", err))
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(buf)
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}

// goldenPath resolves a golden file path below the repository root.
func goldenPath(t *testing.T, name string) string {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	return filepath.Join(root, filepath.FromSlash(goldenRelDir), name+".json")
}

// loadGoldenFile reads and decodes one golden group.
func loadGoldenFile(t *testing.T, group string) goldenFile {
	t.Helper()
	path := goldenPath(t, group)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v", path, err)
	}
	var file goldenFile
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("decode golden %s: %v", path, err)
	}
	if file.Group != group {
		t.Fatalf("golden %s declares group %q, want %q", path, file.Group, group)
	}
	return file
}

// writeGoldenFile rewrites one golden group with the freshly captured shapes.
func writeGoldenFile(t *testing.T, group string, file goldenFile) {
	t.Helper()
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		t.Fatalf("encode golden %s: %v", group, err)
	}
	path := goldenPath(t, group)
	if err := os.WriteFile(path, append(raw, '\n'), 0o644); err != nil {
		t.Fatalf("write golden %s: %v", path, err)
	}
}

// capabilityDocument is the parsed CapabilityStatement used for validation.
type capabilityDocument struct {
	ResourceType string `json:"resourceType"`
	Rest         []struct {
		Resource []struct {
			Type        string `json:"type"`
			SearchParam []struct {
				Name string `json:"name"`
			} `json:"searchParam"`
		} `json:"resource"`
	} `json:"rest"`
}

// loadCaptureCapability reads testdata/capability.json into a lookup table.
func loadCaptureCapability(t *testing.T) map[string]map[string]bool {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(capabilityRelPath)))
	if err != nil {
		t.Fatalf("read capability statement: %v", err)
	}
	var document capabilityDocument
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("decode capability statement: %v", err)
	}
	if document.ResourceType != "CapabilityStatement" {
		t.Fatalf("capability statement resourceType = %q, want CapabilityStatement", document.ResourceType)
	}
	declared := map[string]map[string]bool{}
	for _, rest := range document.Rest {
		for _, resource := range rest.Resource {
			if declared[resource.Type] == nil {
				declared[resource.Type] = map[string]bool{}
			}
			for _, param := range resource.SearchParam {
				declared[resource.Type][param.Name] = true
			}
		}
	}
	if len(declared) == 0 {
		t.Fatalf("capability statement declares no resources")
	}
	return declared
}

// validateCapabilityClaims asserts that every case only touches capability
// entries the statement declares.
func validateCapabilityClaims(t *testing.T, declared map[string]map[string]bool, group string, file goldenFile) {
	t.Helper()
	for _, c := range file.Cases {
		if c.Capability == nil {
			continue
		}
		params, ok := declared[c.Capability.ResourceType]
		if !ok {
			t.Fatalf("%s/%s: capability statement does not declare %q", group, c.Name, c.Capability.ResourceType)
		}
		for _, param := range c.Capability.SearchParams {
			if !params[param] {
				t.Fatalf("%s/%s: capability statement does not declare %s.%s", group, c.Name, c.Capability.ResourceType, param)
			}
		}
	}
}

// jsonText renders a value for failure messages.
func jsonText(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return string(raw)
}
