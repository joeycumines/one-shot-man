package procexit

import (
	"errors"
	"syscall"
)

// IsCompletedProcessSignalError reports whether err only indicates that the
// target had already completed when it was signaled.
func IsCompletedProcessSignalError(err error) bool {
	return errors.Is(err, syscall.ESRCH)
}
