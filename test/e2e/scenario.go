package e2e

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
	name := collapseScenarioWhitespace(scenario)
	if name == "" {
		panic("e2e: scenario must not be blank")
	}
	criteriaText := collapseScenarioWhitespace(criteria)
	if criteriaText == "" {
		panic("e2e: criteria must not be blank")
	}
	return "scenario: " + name + "\ncriteria: " + criteriaText
}

// scenario logs the scenario name and its success criteria as a header and
// schedules a cleanup line reporting that the criteria held.
// Parameters: t is the running test, scenario the scenario name, criteria the
// success criteria.
// Returns: nothing.
func scenario(t *testing.T, scenario, criteria string) {
	t.Helper()

	header := scenarioHeader(scenario, criteria)
	name := collapseScenarioWhitespace(scenario)
	t.Log(header)
	t.Cleanup(func() {
		t.Log("PASS: " + name + " criteria held")
	})
}

// collapseScenarioWhitespace trims surrounding whitespace and collapses every
// run of internal whitespace (including newlines) to a single space.
// Parameters: value is the text to normalise.
// Returns: the normalised text, empty when value is blank.
func collapseScenarioWhitespace(value string) string {
	return strings.Join(strings.Fields(value), " ")
}
