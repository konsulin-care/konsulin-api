package apidocs

import (
	"context"
	"testing"
)

// TestToOpenAPI generates a valid document with one operation per endpoint.
func TestToOpenAPI(t *testing.T) {
	t.Parallel()

	endpoints, err := Load(fixtureDir(t))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	doc, err := ToOpenAPI(endpoints, Info{Title: "Fixture API", Version: "1.2.3"})
	if err != nil {
		t.Fatalf("ToOpenAPI() error = %v", err)
	}
	if doc.Info == nil || doc.Info.Title != "Fixture API" || doc.Info.Version != "1.2.3" {
		t.Fatalf("Info = %+v, want title Fixture API version 1.2.3", doc.Info)
	}
	if err := doc.Validate(context.Background()); err != nil {
		t.Fatalf("document validation failed: %v", err)
	}

	operations := 0
	for path, item := range doc.Paths.Map() {
		if path == "" {
			t.Fatalf("empty path in document")
		}
		operations += len(item.Operations())
	}
	if operations != len(endpoints) {
		t.Fatalf("document holds %d operations, want %d", operations, len(endpoints))
	}

	item := doc.Paths.Find("/api/v1/auth/magiclink")
	if item == nil {
		t.Fatalf("missing path /api/v1/auth/magiclink")
	}
	operation := item.Post
	if operation == nil {
		t.Fatalf("missing POST operation for /api/v1/auth/magiclink")
	}
	if operation.Summary != "Send Magic Link" {
		t.Errorf("Summary = %q, want Send Magic Link", operation.Summary)
	}
	if operation.Responses == nil {
		t.Fatalf("operation has no responses")
	}
}

// TestToOpenAPIRejectsInvalidEndpoint verifies bad endpoints surface errors.
func TestToOpenAPIRejectsInvalidEndpoint(t *testing.T) {
	t.Parallel()

	_, err := ToOpenAPI([]Endpoint{{Name: "Broken", Method: "GET", Path: "no-slash", File: "broken.yml"}}, Info{})
	if err == nil {
		t.Fatalf("ToOpenAPI() error = nil, want error")
	}
}

// TestToOpenAPIDefaults verifies empty info falls back to defaults.
func TestToOpenAPIDefaults(t *testing.T) {
	t.Parallel()

	doc, err := ToOpenAPI(nil, Info{})
	if err != nil {
		t.Fatalf("ToOpenAPI() error = %v", err)
	}
	if doc.Info == nil {
		t.Fatalf("Info = nil")
	}
	if doc.Info.Title == "" || doc.Info.Version == "" {
		t.Errorf("Info = %+v, want non-empty title and version", doc.Info)
	}
	if err := doc.Validate(context.Background()); err != nil {
		t.Fatalf("document validation failed: %v", err)
	}
}
