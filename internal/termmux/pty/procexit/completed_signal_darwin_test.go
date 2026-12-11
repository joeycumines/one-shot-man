//go:build darwin

package procexit

import (
	"errors"
	"fmt"
	"syscall"
	"testing"
)

func TestIsCompletedProcessSignalError(t *testing.T) {
	bareEPERM := errors.Join(fmt.Errorf("query process group: %w", syscall.EPERM), syscall.ESRCH)
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "esrch", err: errors.Join(syscall.ESRCH, syscall.ESRCH), want: true},
		{name: "zombie_eperm", err: bareEPERM, want: true},
		{name: "independent_failure_joined", err: errors.Join(bareEPERM, errors.New("independent")), want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsCompletedProcessSignalError(tc.err); got != tc.want {
				t.Fatalf("IsCompletedProcessSignalError(%v)=%v want %v", tc.err, got, tc.want)
			}
		})
	}
}
