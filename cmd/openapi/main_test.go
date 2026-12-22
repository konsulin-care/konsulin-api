package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

// realDocsDir returns the repository docs/api directory relative to this package.
func realDocsDir() string {
	return filepath.Join("..", "..", "docs", "api")
}

// TestRunWritesValidDocument generates the document for the real docs/api tree.
func TestRunWritesValidDocument(t *testing.T) {
	t.Parallel()

	outPath := filepath.Join(t.TempDir(), "nested", "openapi.json")
	var stdout, stderr bytes.Buffer

	if err := run([]string{"-docs", realDocsDir(), "-out", outPath, "-title", "Konsulin API", "-version", "1.0.0", "-server", "http://localhost:8080"}, &stdout, &stderr); err != nil {
		t.Fatalf("run() error = %v (stderr: %s)", err, stderr.String())
	}
	if stdout.Len() == 0 {
		t.Errorf("run() wrote no progress to stdout")
	}

	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read generated document: %v", err)
	}

	doc := &openapi3.T{}
	if err := json.Unmarshal(data, doc); err != nil {
		t.Fatalf("decode generated document: %v", err)
	}
	if err := doc.Validate(context.Background()); err != nil {
		t.Fatalf("generated document failed validation: %v", err)
	}
	if doc.Info == nil || doc.Info.Title != "Konsulin API" {
		t.Errorf("Info = %+v, want title Konsulin API", doc.Info)
	}
	if len(doc.Servers) == 0 || doc.Servers[0].URL != "http://localhost:8080" {
		t.Errorf("Servers = %+v, want http://localhost:8080", doc.Servers)
	}

	item := doc.Paths.Find("/api/v1/auth/magiclink")
	if item == nil || item.Post == nil {
		t.Fatalf("missing POST /api/v1/auth/magiclink operation")
	}
}

// TestRunFailsOnMalformedCollection verifies a bad request file is named and
// no output is written.
func TestRunFailsOnMalformedCollection(t *testing.T) {
	t.Parallel()

	docsDir := t.TempDir()
	brokenPath := filepath.Join(docsDir, "broken.yml")
	if err := os.WriteFile(brokenPath, []byte("info:\n  name: Broken\ntype: http\n"), 0o600); err != nil {
		t.Fatalf("write malformed request: %v", err)
	}

	outPath := filepath.Join(t.TempDir(), "openapi.json")
	var stdout, stderr bytes.Buffer

	err := run([]string{"-docs", docsDir, "-out", outPath}, &stdout, &stderr)
	if err == nil {
		t.Fatalf("run() error = nil, want error")
	}
	if !strings.Contains(err.Error(), "broken.yml") {
		t.Errorf("error = %q, want it to name broken.yml", err.Error())
	}
	if _, statErr := os.Stat(outPath); !os.IsNotExist(statErr) {
		t.Errorf("output file exists after failure, want none (stat error: %v)", statErr)
	}
}
