package apidocs

import (
	"encoding/json"
	"testing"
)

const schemaRequest = `info:
  name: Create Item
  type: http
  seq: 1
http:
  method: POST
  url: "{{process.env.APP_BASE_URL}}/api/v1/items/{{itemId}}?dryRun=true&verbose=false"
  headers:
    - name: X-API-Key
      value: "{{process.env.SUPERADMIN_API_KEY}}"
    - name: Authorization
      value: "Bearer token"
    - name: X-Trace
      value: trace-id
  body:
    type: json
    data: |-
      {"name":"box","count":2,"ratio":1.5,"active":true,"nested":{"tags":["a","b"],"depth":3}}
examples:
  - name: Created
    response:
      status: "201"
      body:
        type: json
        data: '{"id":"1","ok":true}'
  - name: Bad request
    response:
      status: 400
      body:
        type: json
        data: '{"error":"invalid"}'
docs: Creates an item.
`

// schemaFixtureDir builds a single request fixture for schema generation.
func schemaFixtureDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "items/create.yml", schemaRequest)
	return dir
}

// documentAsMap marshals a generated document into a generic JSON map so the
// assertions stay independent of kin-openapi struct versions.
func documentAsMap(t *testing.T, doc any) map[string]any {
	t.Helper()
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal document: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal document: %v", err)
	}
	return raw
}

// objectMap navigates raw generically and fails the test when a key is absent.
func objectMap(t *testing.T, parent map[string]any, key string) map[string]any {
	t.Helper()
	value, ok := parent[key]
	if !ok {
		t.Fatalf("missing key %q in %v", key, parent)
	}
	child, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("key %q = %T, want object", key, value)
	}
	return child
}

// arrayValue returns a raw JSON array and fails the test when absent.
func arrayValue(t *testing.T, parent map[string]any, key string) []any {
	t.Helper()
	value, ok := parent[key]
	if !ok {
		t.Fatalf("missing key %q in %v", key, parent)
	}
	items, ok := value.([]any)
	if !ok {
		t.Fatalf("key %q = %T, want array", key, value)
	}
	return items
}

// TestToOpenAPIParameters verifies path placeholders and query keys become
// required path parameters and string query parameters.
func TestToOpenAPIParameters(t *testing.T) {
	t.Parallel()

	endpoints, err := Load(schemaFixtureDir(t))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	doc, err := ToOpenAPI(endpoints, Info{})
	if err != nil {
		t.Fatalf("ToOpenAPI() error = %v", err)
	}

	raw := documentAsMap(t, doc)
	pathItem := objectMap(t, objectMap(t, raw, "paths"), "/api/v1/items/{itemId}")
	operation := objectMap(t, pathItem, "post")
	parameters := arrayValue(t, operation, "parameters")

	found := map[string]map[string]any{}
	for _, entry := range parameters {
		param, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("parameter = %T, want object", entry)
		}
		name, _ := param["name"].(string)
		location, _ := param["in"].(string)
		found[location+":"+name] = param
	}

	pathParam, ok := found["path:itemId"]
	if !ok {
		t.Fatalf("missing path parameter itemId: %v", found)
	}
	if required, _ := pathParam["required"].(bool); !required {
		t.Errorf("path parameter itemId required = %v, want true", pathParam["required"])
	}
	if schema := objectMap(t, pathParam, "schema"); schema["type"] != "string" {
		t.Errorf("path parameter itemId type = %v, want string", schema["type"])
	}

	for _, name := range []string{"dryRun", "verbose"} {
		queryParam, ok := found["query:"+name]
		if !ok {
			t.Fatalf("missing query parameter %s: %v", name, found)
		}
		if schema := objectMap(t, queryParam, "schema"); schema["type"] != "string" {
			t.Errorf("query parameter %s type = %v, want string", name, schema["type"])
		}
	}
}

// TestToOpenAPISchemas verifies request and response schemas are inferred from
// JSON examples and response codes come from the example statuses.
func TestToOpenAPISchemas(t *testing.T) {
	t.Parallel()

	endpoints, err := Load(schemaFixtureDir(t))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	doc, err := ToOpenAPI(endpoints, Info{})
	if err != nil {
		t.Fatalf("ToOpenAPI() error = %v", err)
	}

	raw := documentAsMap(t, doc)
	pathItem := objectMap(t, objectMap(t, raw, "paths"), "/api/v1/items/{itemId}")
	operation := objectMap(t, pathItem, "post")

	request := objectMap(t, operation, "requestBody")
	requestSchema := objectMap(t, objectMap(t, objectMap(t, request, "content"), "application/json"), "schema")
	if requestSchema["type"] != "object" {
		t.Fatalf("request schema type = %v, want object", requestSchema["type"])
	}
	requestProps := objectMap(t, requestSchema, "properties")
	wantTypes := map[string]string{
		"name":   "string",
		"count":  "integer",
		"ratio":  "number",
		"active": "boolean",
		"nested": "object",
	}
	for name, want := range wantTypes {
		property := objectMap(t, requestProps, name)
		if property["type"] != want {
			t.Errorf("request property %s type = %v, want %s", name, property["type"], want)
		}
	}
	nestedProps := objectMap(t, objectMap(t, requestProps, "nested"), "properties")
	tags := objectMap(t, nestedProps, "tags")
	if tags["type"] != "array" {
		t.Errorf("nested tags type = %v, want array", tags["type"])
	}
	if items := objectMap(t, tags, "items"); items["type"] != "string" {
		t.Errorf("nested tags items type = %v, want string", items["type"])
	}

	responses := objectMap(t, operation, "responses")
	for _, status := range []string{"201", "400"} {
		response := objectMap(t, responses, status)
		content := objectMap(t, response, "content")
		schema := objectMap(t, objectMap(t, content, "application/json"), "schema")
		if schema["type"] != "object" {
			t.Errorf("response %s schema type = %v, want object", status, schema["type"])
		}
	}
	createdProps := objectMap(t, objectMap(t, objectMap(t, objectMap(t, objectMap(t, responses, "201"), "content"), "application/json"), "schema"), "properties")
	if createdProps["id"] == nil || createdProps["ok"] == nil {
		t.Errorf("response 201 properties = %v, want id and ok", createdProps)
	}
}

// assertSecurityHeadersAreParameters verifies security headers are not emitted
// as header parameters.
func assertSecurityHeadersAreParameters(t *testing.T, operation map[string]any) {
	t.Helper()
	for _, entry := range arrayValue(t, operation, "parameters") {
		param, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("parameter = %T, want object", entry)
		}
		if param["in"] != "header" {
			continue
		}
		name, _ := param["name"].(string)
		switch name {
		case "X-API-Key", "Authorization":
			t.Errorf("security header %s emitted as parameter", name)
		}
	}
}

// assertSecuritySchemes verifies the ApiKeyAuth and BearerAuth scheme metadata.
func assertSecuritySchemes(t *testing.T, raw map[string]any) {
	t.Helper()
	schemes := objectMap(t, objectMap(t, raw, "components"), "securitySchemes")
	apiKey := objectMap(t, schemes, "ApiKeyAuth")
	if apiKey["type"] != "apiKey" || apiKey["in"] != "header" || apiKey["name"] != "X-API-Key" {
		t.Errorf("ApiKeyAuth = %v, want apiKey in header X-API-Key", apiKey)
	}
	bearer := objectMap(t, schemes, "BearerAuth")
	if bearer["type"] != "http" || bearer["scheme"] != "bearer" {
		t.Errorf("BearerAuth = %v, want http bearer", bearer)
	}
}

// assertSecurityRequirements verifies both schemes appear as operation security
// requirements.
func assertSecurityRequirements(t *testing.T, operation map[string]any) {
	t.Helper()
	security := arrayValue(t, operation, "security")
	if len(security) != 2 {
		t.Fatalf("security = %v, want two requirements", security)
	}
	seen := map[string]bool{}
	for _, entry := range security {
		requirement, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("security entry = %T, want object", entry)
		}
		for name := range requirement {
			seen[name] = true
		}
	}
	if !seen["ApiKeyAuth"] || !seen["BearerAuth"] {
		t.Errorf("security requirements = %v, want ApiKeyAuth and BearerAuth", seen)
	}
}

// TestToOpenAPISecurity verifies X-API-Key and Authorization become security
// schemes and are not emitted as header parameters.
func TestToOpenAPISecurity(t *testing.T) {
	t.Parallel()

	endpoints, err := Load(schemaFixtureDir(t))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	doc, err := ToOpenAPI(endpoints, Info{})
	if err != nil {
		t.Fatalf("ToOpenAPI() error = %v", err)
	}

	raw := documentAsMap(t, doc)
	pathItem := objectMap(t, objectMap(t, raw, "paths"), "/api/v1/items/{itemId}")
	operation := objectMap(t, pathItem, "post")

	assertSecurityHeadersAreParameters(t, operation)
	assertSecuritySchemes(t, raw)
	assertSecurityRequirements(t, operation)
}
