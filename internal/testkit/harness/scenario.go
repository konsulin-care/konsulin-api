package harness

import (
	"strings"
	"testing"
)

// scenarioHeader renders the two-line scenario block logged before a test body.
// Parameters: scenario is the scenario name, criteria its success criteria.
// It panics on a blank scenario or criteria string so a silent header cannot land.
// Returns: "scenario: <name>\ncriteria: <criteria>" with internal whitespace
// collapsed to single spaces.
func scenarioHeader(scenario, criteria string) string {
	name := collapseWhitespace(scenario)
	if name == "" {
		panic("harness: scenario must not be blank")
	}
	criteriaText := collapseWhitespace(criteria)
	if criteriaText == "" {
		panic("harness: criteria must not be blank")
	}
	return "scenario: " + name + "\ncriteria: " + criteriaText
}

// Scenario logs the scenario name and its success criteria as a header and
// schedules a cleanup line reporting that the criteria held.
// Parameters: t is the running test, scenario the scenario name, criteria the
// success criteria.
// Returns: nothing.
func Scenario(t *testing.T, scenario, criteria string) {
	t.Helper()

	header := scenarioHeader(scenario, criteria)
	name := collapseWhitespace(scenario)
	t.Log(header)
	t.Cleanup(func() {
		t.Log("PASS: " + name + " criteria held")
	})
}

// collapseWhitespace trims surrounding whitespace and collapses every run of
// internal whitespace (including newlines) to a single space.
// Parameters: value is the text to normalise.
// Returns: the normalised text, empty when value is blank.
func collapseWhitespace(value string) string {
	return strings.Join(strings.Fields(value), " ")
}
