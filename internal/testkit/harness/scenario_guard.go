package harness

import (
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strconv"
	"strings"
)

// scenarioCallee is the name of the narration helper the guard looks for.
const scenarioCallee = "Scenario"

// MissingScenarioHeaders scans Go source files for scenario tests that do not
// narrate themselves. It parses each file with go/parser (comments off) and
// reports every top-level `func Test...(t *testing.T)` whose body contains no
// call to Scenario, plus every Scenario call whose criteria argument is a blank
// string literal.
// Parameters: files maps a display name (usually the file path) to its source.
// Returns: a sorted slice of "file:TestName" and
// "file:TestName:blank criteria" entries, or nil when any file cannot be parsed
// (the caller surfaces the offending file name).
func MissingScenarioHeaders(files map[string][]byte) []string {
	names := sortedFileNames(files)
	missing := make([]string, 0, len(names))
	for _, name := range names {
		offenders, ok := fileMissingHeaders(name, files[name])
		if !ok {
			return nil
		}
		missing = append(missing, offenders...)
	}
	sort.Strings(missing)
	return missing
}

// sortedFileNames returns the keys of files in ascending order so the scan is
// deterministic.
// Parameters: files maps display names to sources.
// Returns: a sorted slice of the map keys.
func sortedFileNames(files map[string][]byte) []string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// fileMissingHeaders scans a single source file for scenario tests that lack a
// header or carry blank criteria.
// Parameters: name is the display name, source is the file content.
// Returns: the offenders found and false when the file cannot be parsed.
func fileMissingHeaders(name string, source []byte) ([]string, bool) {
	file, err := parser.ParseFile(token.NewFileSet(), name, source, 0)
	if err != nil {
		return nil, false
	}
	missing := make([]string, 0)
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Body == nil || !isScenarioTestFunc(fn) {
			continue
		}
		missing = append(missing, scenarioTestOffenders(name, fn)...)
	}
	return missing, true
}

// scenarioTestOffenders returns the offender entries for a single test
// function.
// Parameters: name is the file display name, fn is the test declaration.
// Returns: zero, one, or two "name:TestName..." entries.
func scenarioTestOffenders(name string, fn *ast.FuncDecl) []string {
	testName := fn.Name.Name
	if !callsScenario(fn.Body) {
		return []string{name + ":" + testName}
	}
	if callsScenarioWithBlankCriteria(fn.Body) {
		return []string{name + ":" + testName + ":blank criteria"}
	}
	return nil
}

// isScenarioTestFunc reports whether fn is a top-level test function taking a
// single *testing.T parameter.
// Parameters: fn is the declaration to inspect.
// Returns: true when the function is a scenario test candidate.
func isScenarioTestFunc(fn *ast.FuncDecl) bool {
	if !strings.HasPrefix(fn.Name.Name, "Test") || fn.Type.Params == nil {
		return false
	}
	if len(fn.Type.Params.List) != 1 {
		return false
	}
	return isTestingPointer(fn.Type.Params.List[0].Type)
}

// isTestingPointer reports whether expr is the type *testing.T.
// Parameters: expr is the parameter type expression.
// Returns: true for a pointer to a selector or identifier named T.
func isTestingPointer(expr ast.Expr) bool {
	star, ok := expr.(*ast.StarExpr)
	if !ok {
		return false
	}
	switch inner := star.X.(type) {
	case *ast.SelectorExpr:
		return inner.Sel.Name == "T"
	case *ast.Ident:
		return inner.Name == "T"
	default:
		return false
	}
}

// callsScenario reports whether body contains any call named Scenario, whether
// bare or qualified (harness.Scenario).
// Parameters: body is the function body to walk.
// Returns: true when at least one call is found.
func callsScenario(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(node ast.Node) bool {
		if found {
			return false
		}
		call, ok := node.(*ast.CallExpr)
		if ok && scenarioCallName(call) != "" {
			found = true
			return false
		}
		return true
	})
	return found
}

// callsScenarioWithBlankCriteria reports whether body contains a Scenario call
// whose criteria argument (the trailing argument) is an empty string literal.
// Parameters: body is the function body to walk.
// Returns: true when at least one such call is found.
func callsScenarioWithBlankCriteria(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(node ast.Node) bool {
		if found {
			return false
		}
		call, ok := node.(*ast.CallExpr)
		if !ok || scenarioCallName(call) == "" || len(call.Args) < 2 {
			return true
		}
		if isBlankStringLiteral(call.Args[len(call.Args)-1]) {
			found = true
			return false
		}
		return true
	})
	return found
}

// scenarioCallName returns the narration helper name for a call to Scenario or
// harness.Scenario and the empty string for anything else.
// Parameters: call is the call expression to inspect.
// Returns: the matched callee name or the empty string.
func scenarioCallName(call *ast.CallExpr) string {
	switch callee := call.Fun.(type) {
	case *ast.Ident:
		if callee.Name == scenarioCallee {
			return scenarioCallee
		}
	case *ast.SelectorExpr:
		if callee.Sel.Name == scenarioCallee {
			return scenarioCallee
		}
	}
	return ""
}

// isBlankStringLiteral reports whether expr is a string literal that decodes to
// an empty string.
// Parameters: expr is the argument expression to inspect.
// Returns: true for "" and backtick-empty literals, false otherwise.
func isBlankStringLiteral(expr ast.Expr) bool {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return false
	}
	value, err := strconv.Unquote(lit.Value)
	if err != nil {
		return false
	}
	return strings.TrimSpace(value) == ""
}
