package harness

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestScenarioHeader_TwoLineBlock_Rendered asserts the header labels the
// scenario name and the criteria on separate lines.
func TestScenarioHeader_TwoLineBlock_Rendered(t *testing.T) {
	t.Parallel()

	header := scenarioHeader("Patient reads own record", "status is 200 and body carries the patient id")

	assert.Equal(t,
		"scenario: Patient reads own record\ncriteria: status is 200 and body carries the patient id",
		header,
	)
}

// TestScenarioHeader_MultilineWhitespace_Collapsed asserts newlines and
// repeated spaces in both arguments collapse to single spaces.
func TestScenarioHeader_MultilineWhitespace_Collapsed(t *testing.T) {
	t.Parallel()

	header := scenarioHeader(
		"  Patient   reads\n\ttheir   own\trecord  ",
		"status\n is   200 and\tbody carries  the id ",
	)

	assert.Equal(t,
		"scenario: Patient reads their own record\ncriteria: status is 200 and body carries the id",
		header,
	)
}

// TestScenarioHeader_BlankScenario_Panics asserts a blank scenario string is
// rejected.
func TestScenarioHeader_BlankScenario_Panics(t *testing.T) {
	t.Parallel()

	require.Panics(t, func() {
		scenarioHeader("   \n\t ", "status is 200")
	})
}

// TestScenarioHeader_BlankCriteria_Panics asserts a blank criteria string is
// rejected.
func TestScenarioHeader_BlankCriteria_Panics(t *testing.T) {
	t.Parallel()

	require.Panics(t, func() {
		scenarioHeader("Patient reads own record", " \n ")
	})
}

// TestScenarioHeader_ScenarioBlankCriteria_Panics asserts Scenario rejects a
// blank criteria string before logging anything.
func TestScenarioHeader_ScenarioBlankCriteria_Panics(t *testing.T) {
	t.Parallel()

	require.Panics(t, func() {
		Scenario(t, "Patient reads own record", "")
	})
}

// TestScenarioHeader_ScenarioBlankScenario_Panics asserts Scenario rejects a
// blank scenario name before logging anything.
func TestScenarioHeader_ScenarioBlankScenario_Panics(t *testing.T) {
	t.Parallel()

	require.Panics(t, func() {
		Scenario(t, "", "status is 200")
	})
}

// TestScenarioHeader_ScenarioValid_LogsAndReportsPass asserts Scenario accepts a
// valid header and schedules its cleanup verdict without panicking.
func TestScenarioHeader_ScenarioValid_LogsAndReportsPass(t *testing.T) {
	t.Parallel()

	t.Run("nested", func(t *testing.T) {
		Scenario(t, "Patient reads own record", "status is 200")
	})
}
