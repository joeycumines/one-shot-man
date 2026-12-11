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
	// Reject joined errors outright: errors.Join(ESRCH, other) must not be
	// classified as a completed-process signal because it carries an
	// independent failure. Walk the chain manually instead of errors.Is.
	for err != nil {
		if _, ok := err.(interface{ Unwrap() []error }); ok {
			return false // errors.Join — independent failures present
		}
		if errors.Is(err, syscall.EPERM) {
			return false // EPERM is a real failure off Darwin
		}
		if err == syscall.ESRCH {
			return true
		}
		err = errors.Unwrap(err)
	}
	return false
}
