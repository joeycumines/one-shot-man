//go:build !darwin && !windows

package procexit

import (
	"errors"
	"os"
	"syscall"
)

// ProcessGroupAbsentAfterExit is Darwin-only: other platforms report ESRCH
// for an absent process group instead of EPERM.
func ProcessGroupAbsentAfterExit(*os.Process) bool { return false }

// IsCompletedProcessSignalError reports whether err only indicates that the
// target had already completed when its process group was signaled. Most
// platforms report ESRCH; Darwin additionally reports EPERM while the exited
// leader is still unreaped.
func IsCompletedProcessSignalError(err error) bool {
	return errors.Is(err, syscall.ESRCH)
}
