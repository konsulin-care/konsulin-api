// Command openapi generates an OpenAPI 3 document from the Bruno
// OpenCollection tree in docs/api.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/konsulin-care/konsulin-api/internal/pkg/apidocs"
)

const (
	defaultDocsDir = "docs/api"
	defaultOutPath = "tmp/openapi.json"
)

// main runs the generator and exits non-zero when generation fails.
func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run generates the OpenAPI document described by args. It loads the
// OpenCollection tree from -docs, converts it with apidocs.ToOpenAPI, validates
// the result with kin-openapi and writes indented JSON to -out, creating the
// output directory when needed. Progress is reported to stdout and flag parsing
// errors to stderr. It returns an error naming the offending file when loading,
// validation, or writing fails, and writes nothing in that case.
func run(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("openapi", flag.ContinueOnError)
	flags.SetOutput(stderr)
	docsDir := flags.String("docs", defaultDocsDir, "OpenCollection directory to load")
	outPath := flags.String("out", defaultOutPath, "path of the generated OpenAPI document")
	title := flags.String("title", "", "API title written to the document info block")
	version := flags.String("version", "", "API version written to the document info block")
	server := flags.String("server", "", "optional server URL added to the document")
	if err := flags.Parse(args); err != nil {
		return err
	}

	endpoints, err := apidocs.Load(*docsDir)
	if err != nil {
		return err
	}
	canonicalizePathVariables(endpoints)

	doc, err := apidocs.ToOpenAPI(endpoints, apidocs.Info{Title: *title, Version: *version})
	if err != nil {
		return err
	}
	if base := strings.TrimSpace(*server); base != "" {
		doc.Servers = append(doc.Servers, &openapi3.Server{URL: base})
	}
	if err := doc.Validate(context.Background()); err != nil {
		return fmt.Errorf("validate %s: %w", *outPath, err)
	}

	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", *outPath, err)
	}
	data = append(data, '\n')

	if dir := filepath.Dir(*outPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("create output directory for %s: %w", *outPath, err)
		}
	}
	if err := os.WriteFile(*outPath, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", *outPath, err)
	}

	if stdout != nil {
		if _, err := fmt.Fprintf(stdout, "wrote %s with %d endpoints\n", *outPath, len(endpoints)); err != nil {
			return fmt.Errorf("report %s: %w", *outPath, err)
		}
	}
	return nil
}

// canonicalizePathVariables rewrites path template variable names so that
// endpoints sharing the same path structure use identical names. OpenAPI
// rejects a document whose paths differ only in template variable names, so
// the shortest documented name is kept per position.
func canonicalizePathVariables(endpoints []apidocs.Endpoint) {
	canonical := map[string][]string{}
	for _, endpoint := range endpoints {
		structure, names := splitPathTemplate(endpoint.Path)
		known, ok := canonical[structure]
		if !ok {
			canonical[structure] = names
			continue
		}
		for i := range known {
			if len(names[i]) < len(known[i]) {
				known[i] = names[i]
			}
		}
	}
	for i := range endpoints {
		structure, _ := splitPathTemplate(endpoints[i].Path)
		endpoints[i].Path = rewritePathTemplate(endpoints[i].Path, canonical[structure])
	}
}

// splitPathTemplate returns the path with every template variable replaced by
// an empty placeholder, plus the template variable names in order.
func splitPathTemplate(path string) (string, []string) {
	var structure strings.Builder
	var names []string
	for i := 0; i < len(path); {
		if path[i] == '{' {
			end := strings.IndexByte(path[i:], '}')
			if end >= 0 {
				names = append(names, path[i+1:i+end])
				structure.WriteString("{}")
				i += end + 1
				continue
			}
		}
		structure.WriteByte(path[i])
		i++
	}
	return structure.String(), names
}

// rewritePathTemplate replaces the template variable names of path with names,
// preserving every other byte.
func rewritePathTemplate(path string, names []string) string {
	var out strings.Builder
	index := 0
	for i := 0; i < len(path); {
		if path[i] == '{' {
			end := strings.IndexByte(path[i:], '}')
			if end >= 0 {
				if index < len(names) {
					out.WriteString("{" + names[index] + "}")
					index++
				} else {
					out.WriteString(path[i : i+end+1])
				}
				i += end + 1
				continue
			}
		}
		out.WriteByte(path[i])
		i++
	}
	return out.String()
}
