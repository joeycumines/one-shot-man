//go:build darwin

package procexit

import (
	"errors"
	"os"
	"syscall"
)

// ProcessGroupAbsentAfterExit reports whether signaling the owned child's
// process group returned the Darwin zombie-identity EPERM. The caller must
// have observed the child's exit without reaping it, so no live member of the
// group can be silently missed: a live group accepts SIGKILL on Darwin.
func ProcessGroupAbsentAfterExit(process *os.Process) bool {
	if process == nil || process.Pid <= 0 {
		return false
	}
	return syscall.Kill(-process.Pid, 0) == syscall.EPERM
}

// IsCompletedProcessSignalError reports whether err's leaf failures are only
// completed-process signals: ESRCH for an absent group, or the paired EPERM
// plus ESRCH that Darwin's process-group query produces for an exited but
// unreaped leader. Additional independent failures survive.
func IsCompletedProcessSignalError(err error) bool {
	leaves := make([]error, 0, 4)
	var collect func(error)
	collect = func(current error) {
		switch typed := current.(type) {
		case nil:
			return
		case interface{ Unwrap() []error }:
			for _, part := range typed.Unwrap() {
				collect(part)
			}
		case interface{ Unwrap() error }:
			collect(typed.Unwrap())
		default:
			leaves = append(leaves, current)
		}
	}
	collect(err)
	var eperm, esrch bool
	for _, leaf := range leaves {
		switch {
		case errors.Is(leaf, syscall.EPERM):
			eperm = true
		case errors.Is(leaf, syscall.ESRCH):
			esrch = true
		default:
			return false
		}
	}
	if eperm {
		return esrch
	}
	return errors.Is(err, syscall.ESRCH)
}
