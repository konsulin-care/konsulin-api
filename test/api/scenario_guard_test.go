package api

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMissingScenarioHeaders_ReportsUnannotatedTest asserts the guard reports a
// top-level test function that never calls Scenario.
func TestMissingScenarioHeaders_ReportsUnannotatedTest(t *testing.T) {
	t.Parallel()

	harness.Scenario(t, "Guard reports unannotated test", "the offender list is file:TestName")

	files := map[string][]byte{
		"sample_test.go": []byte(`package sample

import "testing"

// TestBare has no scenario header.
func TestBare(t *testing.T) {
	t.Log("nothing narrated")
}
`),
	}

	assert.Equal(t, []string{"sample_test.go:TestBare"}, harness.MissingScenarioHeaders(files))
}

// TestMissingScenarioHeaders_ReportsBlankCriteria asserts the guard reports a
// Scenario call whose criteria argument is a blank string literal.
func TestMissingScenarioHeaders_ReportsBlankCriteria(t *testing.T) {
	t.Parallel()

	harness.Scenario(t, "Guard reports blank criteria", "the offender list carries a blank criteria suffix")

	files := map[string][]byte{
		"blank_test.go": []byte("package sample\n\nimport (\n\t\"testing\"\n\n\tharness \"example.test/harness\"\n)\n\nfunc TestBlank(t *testing.T) {\n\tharness.Scenario(t, \"scenario name\", \"   \")\n}\n"),
	}

	assert.Equal(t, []string{"blank_test.go:TestBlank:blank criteria"}, harness.MissingScenarioHeaders(files))
}

// TestMissingScenarioHeaders_TableCases asserts the guard accepts narrated tests
// and rejects each unannotated shape through synthetic sources.
func TestMissingScenarioHeaders_TableCases(t *testing.T) {
	t.Parallel()

	harness.Scenario(t, "Guard table cases", "each synthetic source yields the expected offender list")

	cases := []struct {
		name  string
		files map[string][]byte
		want  []string
	}{
		{
			name: "narrated test passes",
			files: map[string][]byte{
				"ok_test.go": []byte("package sample\n\nimport (\n\t\"testing\"\n\n\tharness \"example.test/harness\"\n)\n\nfunc TestOK(t *testing.T) {\n\tharness.Scenario(t, \"reads own record\", \"status is 200\")\n}\n"),
			},
			want: []string{},
		},
		{
			name: "bare scenario call without selector is accepted",
			files: map[string][]byte{
				"bare_call_test.go": []byte("package sample\n\nimport \"testing\"\n\nfunc TestNarrated(t *testing.T) {\n\tScenario(t, \"reads own record\", \"status is 200\")\n}\n"),
			},
			want: []string{},
		},
		{
			name: "helper function is ignored",
			files: map[string][]byte{
				"helper_test.go": []byte("package sample\n\nimport \"testing\"\n\nfunc helper(t *testing.T) {\n\tt.Log(\"not a test\")\n}\n"),
			},
			want: []string{},
		},
		{
			name: "multiple offenders are sorted",
			files: map[string][]byte{
				"b_test.go": []byte("package sample\n\nimport \"testing\"\n\nfunc TestSecond(t *testing.T) {\n\tt.Log(\"bare\")\n}\n"),
				"a_test.go": []byte("package sample\n\nimport \"testing\"\n\nfunc TestFirst(t *testing.T) {\n\tt.Log(\"bare\")\n}\n"),
			},
			want: []string{"a_test.go:TestFirst", "b_test.go:TestSecond"},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			harness.Scenario(t, "Guard case "+tc.name, "the offender list matches want")

			if tc.want == nil {
				tc.want = []string{}
			}
			assert.Equal(t, tc.want, harness.MissingScenarioHeaders(tc.files))
		})
	}
}

// TestMissingScenarioHeaders_UnparseableReturnsNil asserts unparseable input
// yields nil instead of a panic.
func TestMissingScenarioHeaders_UnparseableReturnsNil(t *testing.T) {
	t.Parallel()

	harness.Scenario(t, "Guard tolerates unparseable source", "the result is nil without a panic")

	files := map[string][]byte{
		"broken_test.go": []byte("package sample\n\nfunc TestBroken( {\n"),
	}

	assert.Nil(t, harness.MissingScenarioHeaders(files))
}

// TestAPIScenarios_AllNarrateThemselves asserts every test/api test file carries
// scenario headers with non-blank criteria.
func TestAPIScenarios_AllNarrateThemselves(t *testing.T) {
	t.Parallel()

	harness.Scenario(
		t,
		"Every API scenario narrates itself",
		"the guard reports no offenders across test/api/*_test.go",
	)

	paths, err := filepath.Glob("*_test.go")
	require.NoError(t, err, "glob test/api/*_test.go")
	require.NotEmpty(t, paths, "test/api must contain scenario test files")

	files := make(map[string][]byte, len(paths))
	for _, path := range paths {
		source, readErr := os.ReadFile(path)
		require.NoError(t, readErr, "read %s", path)
		files["test/api/"+path] = source
	}

	offenders := harness.MissingScenarioHeaders(files)
	for _, offender := range offenders {
		t.Logf("missing scenario header: %s", offender)
	}
	require.Empty(t, offenders, "every test/api scenario must call harness.Scenario with criteria")
}
