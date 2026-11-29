package apidocs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

// Info carries the document level metadata written into the generated spec.
type Info struct {
	// Title is the API title; defaults to "Konsulin API" when empty.
	Title string
	// Version is the API version; defaults to "1.0.0" when empty.
	Version string
	// Description is the optional API description.
	Description string
}

const (
	defaultTitle   = "Konsulin API"
	defaultVersion = "1.0.0"
	openapiVersion = "3.0.3"
	keyDescription = "description"
	keyRequired    = "required"
)

// operationIDPattern keeps operation ids valid and stable.
var operationIDPattern = regexp.MustCompile(`[^A-Za-z0-9]+`)

// pathParamPattern matches OpenAPI path templates such as {service}.
var pathParamPattern = regexp.MustCompile(`\{([^{}]+)\}`)

// ToOpenAPI renders endpoints as a validated OpenAPI 3 document. One operation
// is emitted per endpoint method and path; endpoints sharing the same method
// and path are folded into a single operation whose documentation is appended.
func ToOpenAPI(endpoints []Endpoint, info Info) (*openapi3.T, error) {
	title := strings.TrimSpace(info.Title)
	if title == "" {
		title = defaultTitle
	}
	version := strings.TrimSpace(info.Version)
	if version == "" {
		version = defaultVersion
	}

	paths := map[string]map[string]any{}
	operations := map[string]any{}

	for _, endpoint := range endpoints {
		if err := validateEndpoint(endpoint); err != nil {
			return nil, err
		}
		path := endpoint.Path
		method := strings.ToLower(endpoint.Method)
		key := method + " " + path

		if existing, ok := operations[key].(map[string]any); ok {
			existing[keyDescription] = appendDocs(existing[keyDescription], endpoint)
			continue
		}

		operation := buildOperation(endpoint, method, path)
		if paths[path] == nil {
			paths[path] = map[string]any{}
		}
		paths[path][method] = operation
		operations[key] = operation
	}

	raw := map[string]any{
		"openapi": openapiVersion,
		"info": map[string]any{
			"title":        title,
			"version":      version,
			keyDescription: info.Description,
		},
		"paths": paths,
	}

	data, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("marshal openapi document: %w", err)
	}
	doc := &openapi3.T{}
	if err := json.Unmarshal(data, doc); err != nil {
		return nil, fmt.Errorf("decode openapi document: %w", err)
	}
	if err := doc.Validate(context.Background()); err != nil {
		return nil, fmt.Errorf("validate openapi document: %w", err)
	}
	return doc, nil
}

// validateEndpoint rejects endpoints that cannot become an OpenAPI operation.
func validateEndpoint(endpoint Endpoint) error {
	if strings.TrimSpace(endpoint.Method) == "" {
		return fmt.Errorf("%s: missing method", endpoint.File)
	}
	if !strings.HasPrefix(endpoint.Path, "/") {
		return fmt.Errorf("%s: path %q must start with /", endpoint.File, endpoint.Path)
	}
	return nil
}

// buildOperation converts one endpoint into an OpenAPI operation object.
func buildOperation(endpoint Endpoint, method, path string) map[string]any {
	operation := map[string]any{
		"operationId":  operationID(method, path),
		"summary":      endpoint.Name,
		keyDescription: appendDocs(nil, endpoint),
		"responses":    buildResponses(endpoint),
	}
	if len(endpoint.Tags) > 0 {
		operation["tags"] = endpoint.Tags
	}
	if params := buildParameters(endpoint); len(params) > 0 {
		operation["parameters"] = params
	}
	if body := buildRequestBody(endpoint); body != nil {
		operation["requestBody"] = body
	}
	return operation
}

// appendDocs appends the endpoint documentation to an existing description.
func appendDocs(current any, endpoint Endpoint) string {
	existing, _ := current.(string)
	docs := strings.TrimSpace(endpoint.Docs)
	if existing == "" {
		if docs != "" {
			return docs
		}
		return endpoint.Name
	}
	if docs == "" {
		return existing
	}
	return existing + "\n\n### " + endpoint.Name + "\n" + docs
}

// buildParameters renders path variables and documented headers as parameters.
func buildParameters(endpoint Endpoint) []any {
	params := pathParameters(endpoint.Path)
	if len(endpoint.Headers) == 0 {
		return params
	}
	names := make([]string, 0, len(endpoint.Headers))
	for name := range endpoint.Headers {
		names = append(names, name)
	}
	sortStrings(names)

	for _, name := range names {
		params = append(params, map[string]any{
			"name":         name,
			"in":           "header",
			keyRequired:    false,
			"schema":       map[string]any{"type": "string"},
			keyDescription: "Documented header value: " + endpoint.Headers[name],
		})
	}
	return params
}

// pathParameters extracts required path template variables from path.
func pathParameters(path string) []any {
	matches := pathParamPattern.FindAllStringSubmatch(path, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := map[string]bool{}
	params := make([]any, 0, len(matches))
	for _, match := range matches {
		name := strings.TrimSpace(match[1])
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		params = append(params, map[string]any{
			"name":      name,
			"in":        "path",
			keyRequired: true,
			"schema":    map[string]any{"type": "string"},
		})
	}
	return params
}

// buildRequestBody renders the raw body example as a JSON request body.
func buildRequestBody(endpoint Endpoint) map[string]any {
	if strings.TrimSpace(endpoint.BodyExample) == "" {
		return nil
	}
	return map[string]any{
		keyRequired: false,
		"content": map[string]any{
			"application/json": map[string]any{"example": payload(endpoint.BodyExample)},
		},
	}
}

// buildResponses renders one response per documented example status code.
func buildResponses(endpoint Endpoint) map[string]any {
	responses := map[string]any{}
	for _, example := range endpoint.Examples {
		status := example.Status
		if status <= 0 {
			continue
		}
		code := fmt.Sprintf("%d", status)
		if _, ok := responses[code]; ok {
			continue
		}
		response := map[string]any{keyDescription: responseDescription(status)}
		if strings.TrimSpace(example.Body) != "" {
			response["content"] = map[string]any{
				"application/json": map[string]any{"example": payload(example.Body)},
			}
		}
		responses[code] = response
	}
	if len(responses) == 0 {
		responses["200"] = map[string]any{keyDescription: http.StatusText(http.StatusOK)}
	}
	return responses
}

// payload decodes raw as JSON when possible and falls back to a plain string.
func payload(raw string) any {
	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return raw
	}
	return decoded
}

// responseDescription returns a human readable description for a status code.
func responseDescription(status int) string {
	if text := http.StatusText(status); text != "" {
		return text
	}
	return fmt.Sprintf("HTTP %d", status)
}

// operationID builds a stable identifier from the method and path template.
func operationID(method, path string) string {
	cleaned := strings.Trim(operationIDPattern.ReplaceAllString(path, "-"), "-")
	if cleaned == "" {
		cleaned = "root"
	}
	return method + "-" + cleaned
}

// sortStrings sorts values in place without importing sort at call sites.
func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}
