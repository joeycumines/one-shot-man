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
	return filetimeDuration(kernel) + filetimeDuration(user)
}

// filetimeDuration converts a Filetime holding a duration in 100-ns ticks,
// as GetProcessTimes reports kernel and user time, to a Duration.
// Filetime.Nanoseconds is for timestamps since 1601: it subtracts that
// epoch's offset from the Unix one, which overflows int64 on a duration.
func filetimeDuration(ft windows.Filetime) time.Duration {
	ticks := int64(ft.HighDateTime)<<32 + int64(ft.LowDateTime)
	return time.Duration(ticks) * 100 * time.Nanosecond
}

// TestProcessCPUTime checks processCPUTime reports a plausible elapsed CPU
// time. GetProcessTimes returns kernel and user time as durations in 100-ns
// ticks, not as timestamps since 1601.
func TestProcessCPUTime(t *testing.T) {
	if got := processCPUTime(t); got < 0 || got > time.Hour {
		t.Fatalf("processCPUTime = %v, want the CPU time this process has consumed", got)
	}
}
