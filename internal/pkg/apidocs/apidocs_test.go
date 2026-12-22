package apidocs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeFile writes content to a path inside dir, creating parent directories.
func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

const openCollectionManifest = `opencollection: 1.0.0
info:
  name: Fixture API
`

const folderManifest = `info:
  name: auth
  type: folder
  seq: 1
request: {}
`

const magicLinkRequest = `info:
  name: Send Magic Link
  type: http
  seq: 1
  tags: [PR, auth]
http:
  method: POST
  url: "{{process.env.APP_BASE_URL}}/api/v1/auth/magiclink"
  headers:
    - name: content-type
      value: application/json
  body:
    type: json
    data: |-
      {"email":"address@domain.tld"}
examples:
  - name: Success
    request:
      url: "{{process.env.APP_BASE_URL}}/api/v1/auth/magiclink"
      method: POST
    response:
      status: 200
      body:
        type: json
        data: '{"success":true}'
docs: |
  Sends a magic link.
`

const templateRequest = `info:
  name: Enqueue Webhook
  type: http
  seq: 2
http:
  method: post
  url: "{{process.env.APP_BASE_URL}}/api/v1/hook/{{service}}?dryRun=true"
docs: Enqueues a webhook.
`

// fixtureDir builds an OpenCollection tree used by the loader tests.
func fixtureDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "opencollection.yml", openCollectionManifest)
	writeFile(t, dir, "auth/folder.yml", folderManifest)
	writeFile(t, dir, "auth/magiclink.yml", magicLinkRequest)
	writeFile(t, dir, "webhooks/enqueue.yml", templateRequest)
	return dir
}

// endpointsByFile indexes loaded endpoints by their base file name.
func endpointsByFile(endpoints []Endpoint) map[string]Endpoint {
	byFile := map[string]Endpoint{}
	for _, endpoint := range endpoints {
		byFile[filepath.Base(endpoint.File)] = endpoint
	}
	return byFile
}

// assertMagicLinkEndpoint verifies the loaded magic-link request fixture.
func assertMagicLinkEndpoint(t *testing.T, magicLink Endpoint) {
	t.Helper()
	if magicLink.Name != "Send Magic Link" {
		t.Errorf("Name = %q, want %q", magicLink.Name, "Send Magic Link")
	}
	if magicLink.Method != "POST" {
		t.Errorf("Method = %q, want POST", magicLink.Method)
	}
	if magicLink.Path != "/api/v1/auth/magiclink" {
		t.Errorf("Path = %q, want /api/v1/auth/magiclink", magicLink.Path)
	}
	if got := magicLink.Headers["content-type"]; got != "application/json" {
		t.Errorf("Headers[content-type] = %q, want application/json", got)
	}
	if !strings.Contains(magicLink.BodyExample, "address@domain.tld") {
		t.Errorf("BodyExample = %q, want email payload", magicLink.BodyExample)
	}
	if len(magicLink.Examples) != 1 {
		t.Fatalf("len(Examples) = %d, want 1", len(magicLink.Examples))
	}
	if magicLink.Examples[0].Status != 200 {
		t.Errorf("Examples[0].Status = %d, want 200", magicLink.Examples[0].Status)
	}
	if magicLink.Examples[0].Body != `{"success":true}` {
		t.Errorf("Examples[0].Body = %q", magicLink.Examples[0].Body)
	}
	if !strings.Contains(magicLink.Docs, "Sends a magic link") {
		t.Errorf("Docs = %q, want markdown docs", magicLink.Docs)
	}
	if len(magicLink.Tags) != 2 || magicLink.Tags[0] != "PR" {
		t.Errorf("Tags = %v, want [PR auth]", magicLink.Tags)
	}
}

// assertTemplateEndpoint verifies the loaded templated webhook request fixture.
func assertTemplateEndpoint(t *testing.T, template Endpoint) {
	t.Helper()
	if template.Method != "POST" {
		t.Errorf("Method = %q, want POST", template.Method)
	}
	if template.Path != "/api/v1/hook/{service}" {
		t.Errorf("Path = %q, want /api/v1/hook/{service}", template.Path)
	}
}

// TestLoadEndpoints verifies one endpoint per request file with normalised paths.
func TestLoadEndpoints(t *testing.T) {
	t.Parallel()

	endpoints, err := Load(fixtureDir(t))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(endpoints) != 2 {
		t.Fatalf("Load() returned %d endpoints, want 2", len(endpoints))
	}

	byFile := endpointsByFile(endpoints)

	magicLink, ok := byFile["magiclink.yml"]
	if !ok {
		t.Fatalf("magiclink.yml not loaded: %v", byFile)
	}
	assertMagicLinkEndpoint(t, magicLink)

	template, ok := byFile["enqueue.yml"]
	if !ok {
		t.Fatalf("enqueue.yml not loaded: %v", byFile)
	}
	assertTemplateEndpoint(t, template)
}

// TestLoadSkipsManifests verifies manifests never become endpoints.
func TestLoadSkipsManifests(t *testing.T) {
	t.Parallel()

	endpoints, err := Load(fixtureDir(t))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	for _, endpoint := range endpoints {
		base := strings.ToLower(filepath.Base(endpoint.File))
		if base == "folder.yml" || base == "opencollection.yml" {
			t.Fatalf("manifest %s loaded as endpoint", endpoint.File)
		}
	}
}

// TestLoadMissingFields verifies load errors name the offending file.
func TestLoadMissingFields(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
	}{
		{
			name: "missing method",
			content: `info:
  name: Broken
http:
  url: "{{process.env.APP_BASE_URL}}/api/v1/broken"
`,
		},
		{
			name: "missing url",
			content: `info:
  name: Broken
http:
  method: GET
`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			writeFile(t, dir, "broken.yml", test.content)
			_, err := Load(dir)
			if err == nil {
				t.Fatalf("Load() error = nil, want error")
			}
			if !strings.Contains(err.Error(), "broken.yml") {
				t.Errorf("error %q does not name broken.yml", err.Error())
			}
		})
	}
}

// TestNormalizePath covers URL to path template conversion rules.
func TestNormalizePath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		rawURL string
		want   string
	}{
		{
			name:   "host placeholder stripped",
			rawURL: "{{process.env.APP_BASE_URL}}/api/v1/auth/signout",
			want:   "/api/v1/auth/signout",
		},
		{
			name:   "query string dropped",
			rawURL: "{{process.env.APP_BASE_URL}}/fhir/Patient?identifier=user|{{userId}}",
			want:   "/fhir/Patient",
		},
		{
			name:   "variable segments templated",
			rawURL: "{{process.env.APP_BASE_URL}}/api/v1/service-request/{{serviceId}}/result",
			want:   "/api/v1/service-request/{serviceId}/result",
		},
		{
			name:   "existing braces preserved",
			rawURL: "{{process.env.APP_BASE_URL}}/api/v1/hook/{service}",
			want:   "/api/v1/hook/{service}",
		},
		{
			name:   "absolute url reduced to path",
			rawURL: "https://example.test/api/v1/health",
			want:   "/api/v1/health",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := NormalizePath(test.rawURL); got != test.want {
				t.Errorf("NormalizePath(%q) = %q, want %q", test.rawURL, got, test.want)
			}
		})
	}
}
