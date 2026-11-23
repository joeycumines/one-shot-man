//go:build !darwin && !windows

package procexit

import (
	"errors"
	"syscall"
	"testing"
)

func TestIsCompletedProcessSignalError(t *testing.T) {
	if !IsCompletedProcessSignalError(syscall.ESRCH) {
		t.Fatal("ESRCH must report a completed process group")
	}
	if IsCompletedProcessSignalError(syscall.EPERM) {
		t.Fatal("EPERM must remain a real failure off Darwin")
	}
	if IsCompletedProcessSignalError(errors.Join(syscall.ESRCH, errors.New("independent"))) {
		t.Fatal("independent failures must not be treated as completed process status")
	}
}
