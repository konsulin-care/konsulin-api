// Package apidocs parses the Bruno OpenCollection tree under docs/api and
// converts the documented requests into an OpenAPI 3 document.
package apidocs

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Endpoint describes one HTTP request documented in the OpenCollection tree.
type Endpoint struct {
	// Name is the human readable request name from info.name.
	Name string
	// Method is the upper-cased HTTP method from http.method.
	Method string
	// Path is the normalised URL path with variables rewritten as OpenAPI
	// path templates, for example /api/v1/hook/{service}.
	Path string
	// Headers holds the documented request headers keyed by header name.
	Headers map[string]string
	// BodyExample is the raw request body payload from http.body.data.
	BodyExample string
	// Examples are the documented request/response pairs.
	Examples []Example
	// Docs is the markdown documentation block of the request.
	Docs string
	// Tags are the tags declared in the request info block.
	Tags []string
	// File is the path of the source request file.
	File string
}

// Example is one documented request/response pair of an endpoint.
type Example struct {
	// Name is the example name.
	Name string
	// Status is the documented response status code.
	Status int
	// Body is the raw documented response body payload.
	Body string
}

type rawHeader struct {
	Name  string `yaml:"name"`
	Value string `yaml:"value"`
}

type rawBody struct {
	Type string `yaml:"type"`
	Data string `yaml:"data"`
}

type rawRequest struct {
	Method  string      `yaml:"method"`
	URL     string      `yaml:"url"`
	Headers []rawHeader `yaml:"headers"`
	Body    *rawBody    `yaml:"body"`
}

type rawResponse struct {
	Status statusCode `yaml:"status"`
	Body   *rawBody   `yaml:"body"`
}

type rawExample struct {
	Name     string       `yaml:"name"`
	Request  *rawRequest  `yaml:"request"`
	Response *rawResponse `yaml:"response"`
}

type rawInfo struct {
	Name string   `yaml:"name"`
	Type string   `yaml:"type"`
	Tags []string `yaml:"tags"`
}

type rawDoc struct {
	Info     rawInfo      `yaml:"info"`
	HTTP     *rawRequest  `yaml:"http"`
	Examples []rawExample `yaml:"examples"`
	Docs     string       `yaml:"docs"`
}

// statusCode decodes a response status written either as a number or a string.
type statusCode int

// UnmarshalYAML accepts both numeric and quoted status codes.
func (s *statusCode) UnmarshalYAML(value *yaml.Node) error {
	raw := strings.TrimSpace(value.Value)
	if raw == "" {
		*s = 0
		return nil
	}
	var code int
	if _, err := fmt.Sscanf(raw, "%d", &code); err != nil {
		return fmt.Errorf("invalid status %q: %w", raw, err)
	}
	*s = statusCode(code)
	return nil
}

// Load walks dir and returns one Endpoint per OpenCollection request file.
// Folder manifests (folder.yml and opencollection.yml) are skipped. Any
// malformed request file yields an error that names the offending file.
func Load(dir string) ([]Endpoint, error) {
	var endpoints []Endpoint
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if !isYAMLFile(path) || isManifest(path) {
			return nil
		}
		endpoint, err := parseFile(path)
		if err != nil {
			return err
		}
		endpoints = append(endpoints, endpoint)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(endpoints, func(i, j int) bool { return endpoints[i].File < endpoints[j].File })
	return endpoints, nil
}

// isYAMLFile reports whether path has a YAML extension.
func isYAMLFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".yml" || ext == ".yaml"
}

// isManifest reports whether path is an OpenCollection folder manifest.
func isManifest(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	return base == "folder.yml" || base == "folder.yaml" ||
		base == "opencollection.yml" || base == "opencollection.yaml"
}

// parseFile reads and validates a single request file.
func parseFile(path string) (Endpoint, error) {
	// #nosec G304 -- path comes from a caller-provided documentation directory.
	data, err := os.ReadFile(path)
	if err != nil {
		return Endpoint{}, fmt.Errorf("read %s: %w", path, err)
	}
	var doc rawDoc
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return Endpoint{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if doc.HTTP == nil {
		return Endpoint{}, fmt.Errorf("%s: missing http block", path)
	}
	if strings.TrimSpace(doc.HTTP.Method) == "" {
		return Endpoint{}, fmt.Errorf("%s: missing http.method", path)
	}
	if strings.TrimSpace(doc.HTTP.URL) == "" {
		return Endpoint{}, fmt.Errorf("%s: missing http.url", path)
	}

	endpoint := Endpoint{
		Name:        strings.TrimSpace(doc.Info.Name),
		Method:      strings.ToUpper(strings.TrimSpace(doc.HTTP.Method)),
		Path:        NormalizePath(doc.HTTP.URL),
		Headers:     map[string]string{},
		BodyExample: bodyData(doc.HTTP.Body),
		Docs:        doc.Docs,
		Tags:        doc.Info.Tags,
		File:        path,
	}
	if endpoint.Name == "" {
		endpoint.Name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	for _, header := range doc.HTTP.Headers {
		name := strings.TrimSpace(header.Name)
		if name == "" {
			continue
		}
		endpoint.Headers[name] = header.Value
	}
	for _, example := range doc.Examples {
		entry := Example{Name: example.Name}
		if example.Response != nil {
			entry.Status = int(example.Response.Status)
			entry.Body = bodyData(example.Response.Body)
		}
		endpoint.Examples = append(endpoint.Examples, entry)
	}
	return endpoint, nil
}

// bodyData returns the raw payload of body, or an empty string when absent.
func bodyData(body *rawBody) string {
	if body == nil {
		return ""
	}
	return body.Data
}

// NormalizePath converts an OpenCollection request URL into an OpenAPI path
// template: any leading {{...}} host placeholder is stripped, the query string
// is dropped and remaining {{var}} segments become {var}.
func NormalizePath(rawURL string) string {
	path := strings.TrimSpace(rawURL)
	if idx := strings.IndexByte(path, '?'); idx >= 0 {
		path = path[:idx]
	}
	path = strings.TrimSpace(path)

	if idx := strings.Index(path, "://"); idx >= 0 {
		path = path[idx+3:]
		if slash := strings.IndexByte(path, '/'); slash >= 0 {
			path = path[slash:]
		} else {
			path = "/"
		}
	} else if strings.HasPrefix(path, "{{") {
		if end := strings.Index(path, "}}"); end >= 0 {
			path = path[end+2:]
		}
	}

	path = rewriteVariables(path)
	for strings.Contains(path, "//") {
		path = strings.ReplaceAll(path, "//", "/")
	}
	if path == "" || !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return path
}

// rewriteVariables converts {{var}} placeholders into {var} path templates.
func rewriteVariables(path string) string {
	var out strings.Builder
	out.Grow(len(path))
	for idx := 0; idx < len(path); {
		if strings.HasPrefix(path[idx:], "{{") {
			if end := strings.Index(path[idx:], "}}"); end >= 0 {
				name := strings.TrimSpace(path[idx+2 : idx+end])
				out.WriteString("{" + name + "}")
				idx += end + 2
				continue
			}
		}
		out.WriteByte(path[idx])
		idx++
	}
	return out.String()
}
