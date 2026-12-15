//go:build windows

package command

import (
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// processCPUTime returns the CPU time (user + system) consumed by this
// process. Performance regression tests measure CPU time instead of
// wall-clock time: CPU time is unaffected by other work competing for the
// machine, while wall-clock time on a shared CI runner can inflate by an
// order of magnitude (see TestViewPerformanceRegression).
func processCPUTime(tb testing.TB) time.Duration {
	tb.Helper()
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(windows.CurrentProcess(), &creation, &exit, &kernel, &user); err != nil {
		tb.Fatalf("GetProcessTimes: %v", err)
	}
	return time.Duration(kernel.Nanoseconds() + user.Nanoseconds())
}
