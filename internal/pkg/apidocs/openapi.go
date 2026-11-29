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
	securitySchemes := map[string]any{}

	for _, endpoint := range endpoints {
		if err := validateEndpoint(endpoint); err != nil {
			return nil, err
		}
		collectSecuritySchemes(endpoint, securitySchemes)

		path := pathOnly(endpoint.Path)
		method := strings.ToLower(endpoint.Method)
		key := method + " " + path

		if existing, ok := operations[key].(map[string]any); ok {
			existing[keyDescription] = appendDocs(existing[keyDescription], endpoint)
			mergeSecurity(existing, endpoint)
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
	if len(securitySchemes) > 0 {
		raw["components"] = map[string]any{"securitySchemes": securitySchemes}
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
	if security := buildSecurityRequirements(endpoint); len(security) > 0 {
		operation["security"] = security
	}
	return operation
}

// mergeSecurity adds security requirements to a folded operation when needed.
func mergeSecurity(operation map[string]any, endpoint Endpoint) {
	security := buildSecurityRequirements(endpoint)
	if len(security) == 0 {
		return
	}
	existing, _ := operation["security"].([]any)
	seen := map[string]bool{}
	for _, requirement := range existing {
		seen[requirementName(requirement)] = true
	}
	for _, requirement := range security {
		if !seen[requirementName(requirement)] {
			existing = append(existing, requirement)
		}
	}
	operation["security"] = existing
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

// operationID builds a stable identifier from the method and path template.
func operationID(method, path string) string {
	cleaned := strings.Trim(operationIDPattern.ReplaceAllString(pathOnly(path), "-"), "-")
	if cleaned == "" {
		cleaned = "root"
	}
	return method + "-" + cleaned
}

// buildRequestBody renders the inferred JSON request body schema.
func buildRequestBody(endpoint Endpoint) map[string]any {
	raw := strings.TrimSpace(endpoint.BodyExample)
	if raw == "" {
		return nil
	}
	return map[string]any{
		keyRequired: false,
		"content": map[string]any{
			"application/json": schemaContent(raw),
		},
	}
}

// buildResponses renders one response per documented example status code with
// an inferred JSON body schema.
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
				"application/json": schemaContent(example.Body),
			}
		}
		responses[code] = response
	}
	if len(responses) == 0 {
		responses["200"] = map[string]any{keyDescription: http.StatusText(http.StatusOK)}
	}
	return responses
}

// responseDescription returns a human readable description for a status code.
func responseDescription(status int) string {
	if text := http.StatusText(status); text != "" {
		return text
	}
	return fmt.Sprintf("HTTP %d", status)
}

// securityScheme maps a documented header name to its security scheme name and
// definition, reporting false when the header is not a security header.
func securityScheme(header string) (string, map[string]any, bool) {
	switch strings.ToLower(strings.TrimSpace(header)) {
	case strings.ToLower(headerAPIKey):
		return apiKeySchemeName, map[string]any{
			schemaTypeKey:    "apiKey",
			parameterInKey:   parameterHeaderLoc,
			parameterNameKey: headerAPIKey,
		}, true
	case strings.ToLower(headerAuth):
		return bearerSchemeName, map[string]any{
			schemaTypeKey: "http",
			"scheme":      "bearer",
		}, true
	default:
		return "", nil, false
	}
}

// collectSecuritySchemes records the schemes required by an endpoint.
func collectSecuritySchemes(endpoint Endpoint, schemes map[string]any) {
	for header := range endpoint.Headers {
		name, definition, ok := securityScheme(header)
		if !ok {
			continue
		}
		if _, exists := schemes[name]; !exists {
			schemes[name] = definition
		}
	}
}

// buildSecurityRequirements renders per-operation security requirements.
func buildSecurityRequirements(endpoint Endpoint) []any {
	seen := map[string]bool{}
	var requirements []any
	for header := range endpoint.Headers {
		name, _, ok := securityScheme(header)
		if !ok || seen[name] {
			continue
		}
		seen[name] = true
		requirements = append(requirements, map[string]any{name: []any{}})
	}
	sortSecurityRequirements(requirements)
	return requirements
}

// sortStrings sorts values in place without importing sort at call sites.
func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}
