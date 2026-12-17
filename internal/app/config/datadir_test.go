package config

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// concurrentDataDirCallers is the number of goroutines that validate the same
// APP_DATA_DIR at once, mirroring the parallel test child processes (and
// parallel replicas) that share one data directory.
const concurrentDataDirCallers = 16

// writeProbePattern is the create-temp pattern the probe file must use so each
// caller owns a distinct probe path.
const writeProbePattern = ".write-probe"

// TestValidateDataDirWritable_concurrentCallersAllSucceed asserts that
// validateDataDirWritable is safe when many callers validate the same
// directory at the same time. A fixed probe file name lets one caller remove
// the probe another caller created, which surfaces as a spurious ENOENT
// "not writable" error.
//
// Parameters:
//   - t: the test harness; the shared directory lives under t.TempDir().
//
// Returns nothing; failures are reported through t.
func TestValidateDataDirWritable_concurrentCallersAllSucceed(t *testing.T) {
	dir := t.TempDir()

	start := make(chan struct{})
	errs := make([]error, concurrentDataDirCallers)
	var wg sync.WaitGroup
	wg.Add(concurrentDataDirCallers)
	for i := 0; i < concurrentDataDirCallers; i++ {
		go func(idx int) {
			defer wg.Done()
			<-start
			errs[idx] = validateDataDirWritable(dir)
		}(i)
	}
	close(start)
	wg.Wait()

	for idx, err := range errs {
		assert.NoErrorf(t, err, "concurrent caller %d must validate %q without error", idx, dir)
	}
}

// TestValidateDataDirWritable_leavesNoProbe asserts that validation cleans up
// after itself: no probe file may remain in APP_DATA_DIR once it returns.
//
// Parameters:
//   - t: the test harness; the checked directory lives under t.TempDir().
//
// Returns nothing; failures are reported through t.
func TestValidateDataDirWritable_leavesNoProbe(t *testing.T) {
	dir := t.TempDir()

	require.NoError(t, validateDataDirWritable(dir))

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, entry := range entries {
		assert.False(t, strings.HasPrefix(entry.Name(), writeProbePattern),
			"validateDataDirWritable must not leave %q behind in %q", entry.Name(), dir)
	}

	leftovers, err := filepath.Glob(filepath.Join(dir, writeProbePattern+"*"))
	require.NoError(t, err)
	assert.Empty(t, leftovers, "validateDataDirWritable must not leave probe files behind")
}
