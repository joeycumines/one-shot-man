//go:build unix

package command

import (
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// processCPUTime returns the CPU time (user + system) consumed by this
// process. Performance regression tests measure CPU time instead of
// wall-clock time: CPU time is unaffected by other work competing for the
// machine, while wall-clock time on a shared CI runner can inflate by an
// order of magnitude (see TestViewPerformanceRegression).
func processCPUTime(tb testing.TB) time.Duration {
	tb.Helper()
	var ru unix.Rusage
	if err := unix.Getrusage(unix.RUSAGE_SELF, &ru); err != nil {
		tb.Fatalf("getrusage: %v", err)
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}
