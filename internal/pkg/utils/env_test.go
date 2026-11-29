package utils

import (
	"bytes"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
)

func TestGetEnvStringUnsetLogsInformational(t *testing.T) {
	silenceEnvWarningsForTest(t, false)

	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	got := GetEnvString("TEST_UNSET_KEY_XYZ", "dflt")
	if got != "dflt" {
		t.Errorf("got %q, want dflt", got)
	}
	out := buf.String()
	if !strings.Contains(out, "TEST_UNSET_KEY_XYZ") || !strings.Contains(out, "not set") || !strings.Contains(out, "built-in default") {
		t.Errorf("unexpected log: %q", out)
	}
	if strings.Contains(out, "Error") {
		t.Errorf("log contains Error: %q", out)
	}
}

// silenceEnvWarningsForTest overrides the process-wide env warning gate for one
// test and resets the once-per-key reporting state, restoring both at cleanup.
func silenceEnvWarningsForTest(t *testing.T, silenced bool) {
	t.Helper()
	previous := envWarningsSilenced
	envWarningsSilenced = func() bool { return silenced }
	reportedEnvKeys = sync.Map{}
	t.Cleanup(func() {
		envWarningsSilenced = previous
		reportedEnvKeys = sync.Map{}
	})
}

func TestMissingEnvKeySilentWhenWarningsSilenced(t *testing.T) {
	silenceEnvWarningsForTest(t, true)

	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	if got := GetEnvString("TEST_SILENCED_MISSING_KEY", "dflt"); got != "dflt" {
		t.Errorf("GetEnvString() = %q, want dflt", got)
	}
	if out := buf.String(); out != "" {
		t.Errorf("expected no log output, got %q", out)
	}
}

func TestMissingEnvKeyLoggedOncePerKey(t *testing.T) {
	silenceEnvWarningsForTest(t, false)

	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	for i := 0; i < 3; i++ {
		GetEnvString("TEST_REPEATED_MISSING_KEY", "dflt")
		GetEnvInt("TEST_REPEATED_MISSING_KEY", 0)
	}
	GetEnvString("TEST_OTHER_MISSING_KEY", "dflt")

	out := buf.String()
	if got := strings.Count(out, "TEST_REPEATED_MISSING_KEY"); got != 1 {
		t.Errorf("repeated key logged %d times, want 1: %q", got, out)
	}
	if !strings.Contains(out, "TEST_OTHER_MISSING_KEY") {
		t.Errorf("other key was not logged: %q", out)
	}
}

func TestGetEnvString(t *testing.T) {
	t.Run("key exists", func(t *testing.T) {
		t.Setenv("TEST_STRING", "hello")
		if got := GetEnvString("TEST_STRING", "default"); got != "hello" {
			t.Errorf("GetEnvString() = %q, want %q", got, "hello")
		}
	})

	t.Run("key missing returns default", func(t *testing.T) {
		t.Setenv("TEST_STRING_MISSING", "")
		if got := GetEnvString("TEST_STRING_MISSING", "default"); got != "default" {
			t.Errorf("GetEnvString() = %q, want %q", got, "default")
		}
	})

	t.Run("empty value returns default", func(t *testing.T) {
		t.Setenv("TEST_STRING_EMPTY", "")
		if got := GetEnvString("TEST_STRING_EMPTY", "default"); got != "default" {
			t.Errorf("GetEnvString() = %q, want %q", got, "default")
		}
	})
}

func TestGetEnvInt(t *testing.T) {
	t.Run("key exists valid int", func(t *testing.T) {
		t.Setenv("TEST_INT", "42")
		if got := GetEnvInt("TEST_INT", 0); got != 42 {
			t.Errorf("GetEnvInt() = %d, want %d", got, 42)
		}
	})

	t.Run("key missing returns default", func(t *testing.T) {
		t.Setenv("TEST_INT_MISSING", "")
		if got := GetEnvInt("TEST_INT_MISSING", 99); got != 99 {
			t.Errorf("GetEnvInt() = %d, want %d", got, 99)
		}
	})

	t.Run("invalid int returns default", func(t *testing.T) {
		t.Setenv("TEST_INT_INVALID", "notanumber")
		if got := GetEnvInt("TEST_INT_INVALID", 7); got != 7 {
			t.Errorf("GetEnvInt() = %d, want %d", got, 7)
		}
	})
}

func TestGetEnvBool(t *testing.T) {
	t.Run("key exists true", func(t *testing.T) {
		t.Setenv("TEST_BOOL", "true")
		if got := GetEnvBool("TEST_BOOL", false); got != true {
			t.Errorf("GetEnvBool() = %v, want %v", got, true)
		}
	})

	t.Run("key exists false", func(t *testing.T) {
		t.Setenv("TEST_BOOL", "false")
		if got := GetEnvBool("TEST_BOOL", true); got != false {
			t.Errorf("GetEnvBool() = %v, want %v", got, false)
		}
	})

	t.Run("invalid bool returns default", func(t *testing.T) {
		t.Setenv("TEST_BOOL_INVALID", "maybe")
		if got := GetEnvBool("TEST_BOOL_INVALID", true); got != true {
			t.Errorf("GetEnvBool() = %v, want %v", got, true)
		}
	})
}

func TestGetEnvFloat(t *testing.T) {
	t.Run("key exists valid float", func(t *testing.T) {
		t.Setenv("TEST_FLOAT", "3.14")
		if got := GetEnvFloat("TEST_FLOAT", 0); got != 3.14 {
			t.Errorf("GetEnvFloat() = %f, want %f", got, 3.14)
		}
	})

	t.Run("invalid float returns default", func(t *testing.T) {
		t.Setenv("TEST_FLOAT_INVALID", "notafloat")
		if got := GetEnvFloat("TEST_FLOAT_INVALID", 1.5); got != 1.5 {
			t.Errorf("GetEnvFloat() = %f, want %f", got, 1.5)
		}
	})
}

func TestGetEnvInt64(t *testing.T) {
	t.Run("key exists valid int64", func(t *testing.T) {
		t.Setenv("TEST_INT64", "9223372036854775807")
		if got := GetEnvInt64("TEST_INT64", 0); got != 9223372036854775807 {
			t.Errorf("GetEnvInt64() = %d, want %d", got, 9223372036854775807)
		}
	})
}

func TestGetEnvUint(t *testing.T) {
	t.Run("key exists valid uint", func(t *testing.T) {
		t.Setenv("TEST_UINT", "100")
		if got := GetEnvUint("TEST_UINT", 0); got != 100 {
			t.Errorf("GetEnvUint() = %d, want %d", got, 100)
		}
	})
}

func TestGetEnvUint64(t *testing.T) {
	t.Run("key exists valid uint64", func(t *testing.T) {
		t.Setenv("TEST_UINT64", "18446744073709551615")
		if got := GetEnvUint64("TEST_UINT64", 0); got != 18446744073709551615 {
			t.Errorf("GetEnvUint64() = %d, want %d", got, uint64(18446744073709551615))
		}
	})
}
