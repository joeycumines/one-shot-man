package procexit

import (
	"errors"
	"os"
	"syscall"
)

// ProcessGroupAbsentAfterExit is Darwin-only: Windows never signals a stale
// process-group identity.
func ProcessGroupAbsentAfterExit(*os.Process) bool { return false }

// IsCompletedProcessSignalError reports whether err only indicates that the
// target had already completed when it was signaled.
func IsCompletedProcessSignalError(err error) bool {
	return errors.Is(err, syscall.ESRCH)
}
