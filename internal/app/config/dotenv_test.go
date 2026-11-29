package config

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"
)

// captureLogOutput runs fn while capturing the standard logger output and
// returns everything written.
//
// Parameters:
//   - fn: the function whose log output should be captured.
//
// Returns the captured log text.
func captureLogOutput(fn func()) string {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	fn()
	return buf.String()
}

func TestReportDotEnvErrorSilentForMissingFile(t *testing.T) {
	out := captureLogOutput(func() {
		reportDotEnvError(fmt.Errorf("loading .env: %w", os.ErrNotExist))
		reportDotEnvError(nil)
	})

	if out != "" {
		t.Errorf("expected no log output for missing .env, got %q", out)
	}
}

func TestReportDotEnvErrorLogsOtherErrors(t *testing.T) {
	errOther := errors.New("permission denied")

	out := captureLogOutput(func() {
		reportDotEnvError(errOther)
	})

	if !strings.Contains(out, "Error loading .env file") {
		t.Errorf("expected .env load error log, got %q", out)
	}
	if !strings.Contains(out, errOther.Error()) {
		t.Errorf("expected original error in log, got %q", out)
	}
}
