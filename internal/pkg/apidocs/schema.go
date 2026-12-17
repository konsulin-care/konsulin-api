package apidocs

import (
	"encoding/json"
	"os"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	apiKeySchemeName = "ApiKeyAuth"
	bearerSchemeName = "BearerAuth"
	headerAPIKey     = "X-API-Key"
	headerAuth       = "Authorization"

	schemaTypeKey      = "type"
	schemaTypeObject   = "object"
	schemaTypeArray    = "array"
	schemaTypeString   = "string"
	schemaTypeBoolean  = "boolean"
	schemaTypeInteger  = "integer"
	schemaTypeNumber   = "number"
	schemaProperties   = "properties"
	schemaItems        = "items"
	schemaKeyword      = "schema"
	schemaExample      = "example"
	parameterNameKey   = "name"
	parameterInKey     = "in"
	parameterHeaderLoc = "header"
	parameterQueryLoc  = "query"
)

// sourceDocument captures the request fields needed to recover query keys that
// NormalizePath strips from the published path.
type sourceDocument struct {
	HTTP *sourceRequest `yaml:"http"`
}

type sourceRequest struct {
	URL    string        `yaml:"url"`
	Params []sourceParam `yaml:"params"`
}

type sourceParam struct {
	Name string `yaml:"name"`
	Type string `yaml:"type"`
}

// inferJSONSchema derives a JSON Schema from a raw JSON example body.
func inferJSONSchema(raw string) (map[string]any, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	return schemaForValue(value), true
}

// schemaForValue infers the OpenAPI schema of one decoded JSON value.
func schemaForValue(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		properties := make(map[string]any, len(typed))
		for key, entry := range typed {
			properties[key] = schemaForValue(entry)
		}
		return map[string]any{schemaTypeKey: schemaTypeObject, schemaProperties: properties}
	case []any:
		items := map[string]any{}
		if len(typed) > 0 {
			items = schemaForValue(typed[0])
		}
		return map[string]any{schemaTypeKey: schemaTypeArray, schemaItems: items}
	case string:
		return map[string]any{schemaTypeKey: schemaTypeString}
	case bool:
		return map[string]any{schemaTypeKey: schemaTypeBoolean}
	case json.Number:
		return map[string]any{schemaTypeKey: numberType(typed.String())}
	case float64:
		if typed == float64(int64(typed)) {
			return map[string]any{schemaTypeKey: schemaTypeInteger}
		}
		return map[string]any{schemaTypeKey: schemaTypeNumber}
	default:
		return map[string]any{}
	}
}

// numberType reports integer for whole JSON numbers and number otherwise.
func numberType(raw string) string {
	if strings.ContainsAny(raw, ".eE") {
		return schemaTypeNumber
	}
	return schemaTypeInteger
}

// schemaContent renders a media type object with an inferred schema, falling
// back to the raw example when the payload is not valid JSON.
func schemaContent(raw string) map[string]any {
	if schema, ok := inferJSONSchema(raw); ok {
		return map[string]any{schemaKeyword: schema}
	}
	return map[string]any{schemaExample: raw}
}

// buildParameters renders path variables, query keys and documented headers.
// Security headers become security schemes instead of parameters.
func buildParameters(endpoint Endpoint) []any {
	params := pathParameters(endpoint.Path)
	for _, name := range queryParameterNames(endpoint) {
		params = append(params, map[string]any{
			parameterNameKey: name,
			parameterInKey:   parameterQueryLoc,
			keyRequired:      false,
			schemaKeyword:    map[string]any{schemaTypeKey: schemaTypeString},
			keyDescription:   "Documented query value.",
		})
	}

	names := make([]string, 0, len(endpoint.Headers))
	for name := range endpoint.Headers {
		if _, _, ok := securityScheme(name); ok {
			continue
		}
		names = append(names, name)
	}
	sortStrings(names)
	for _, name := range names {
		params = append(params, map[string]any{
			parameterNameKey: name,
			parameterInKey:   parameterHeaderLoc,
			keyRequired:      false,
			schemaKeyword:    map[string]any{schemaTypeKey: schemaTypeString},
			keyDescription:   "Documented header value: " + endpoint.Headers[name],
		})
	}
	return params
}

// pathParameters extracts required path template variables from path.
func pathParameters(path string) []any {
	matches := pathParamPattern.FindAllStringSubmatch(pathOnly(path), -1)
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
			parameterNameKey: name,
			parameterInKey:   "path",
			keyRequired:      true,
			schemaKeyword:    map[string]any{schemaTypeKey: schemaTypeString},
		})
	}
	return params
}

// pathOnly strips any query string from a path template.
func pathOnly(path string) string {
	if idx := strings.IndexByte(path, '?'); idx >= 0 {
		return path[:idx]
	}
	return path
}

// queryParameterNames collects documented query keys from the endpoint path and
// the source request file, since normalisation drops the query string.
func queryParameterNames(endpoint Endpoint) []string {
	collector := newQueryCollector()
	collector.addURL(endpoint.Path)
	collector.addSourceFile(endpoint.File)
	return collector.sortedNames()
}

// queryCollector accumulates unique query parameter names in insertion order.
type queryCollector struct {
	seen  map[string]bool
	names []string
}

// newQueryCollector creates an empty collector.
func newQueryCollector() *queryCollector {
	return &queryCollector{seen: map[string]bool{}}
}

// add records a query key once, trimming whitespace.
func (c *queryCollector) add(key string) {
	key = strings.TrimSpace(key)
	if key == "" || c.seen[key] {
		return
	}
	c.seen[key] = true
	c.names = append(c.names, key)
}

// addURL records every key found in the query string of rawURL.
func (c *queryCollector) addURL(rawURL string) {
	query := queryPart(rawURL)
	if query == "" {
		return
	}
	for _, pair := range strings.Split(query, "&") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		if idx := strings.IndexByte(pair, '='); idx >= 0 {
			pair = pair[:idx]
		}
		c.add(pair)
	}
}

// addSourceFile records query keys from the request file, when it exists.
func (c *queryCollector) addSourceFile(path string) {
	if path == "" {
		return
	}
	// #nosec G304 -- path comes from the caller-provided docs tree.
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var doc sourceDocument
	if yaml.Unmarshal(data, &doc) != nil || doc.HTTP == nil {
		return
	}
	c.addURL(doc.HTTP.URL)
	for _, param := range doc.HTTP.Params {
		if strings.EqualFold(strings.TrimSpace(param.Type), parameterQueryLoc) {
			c.add(param.Name)
		}
	}
}

// sortedNames returns the collected names in stable order.
func (c *queryCollector) sortedNames() []string {
	sortStrings(c.names)
	return c.names
}

// queryPart returns the query string of rawURL without the fragment.
func queryPart(rawURL string) string {
	idx := strings.IndexByte(rawURL, '?')
	if idx < 0 {
		return ""
	}
	query := rawURL[idx+1:]
	if hash := strings.IndexByte(query, '#'); hash >= 0 {
		query = query[:hash]
	}
	return query
}

// sortSecurityRequirements orders requirements by scheme name for stability.
func sortSecurityRequirements(requirements []any) {
	for i := 1; i < len(requirements); i++ {
		for j := i; j > 0 && requirementName(requirements[j]) < requirementName(requirements[j-1]); j-- {
			requirements[j], requirements[j-1] = requirements[j-1], requirements[j]
		}
	}
}

// requirementName returns the single scheme name of a security requirement.
func requirementName(requirement any) string {
	entry, _ := requirement.(map[string]any)
	for name := range entry {
		return name
	}
	return ""
}
