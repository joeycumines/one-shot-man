//go:build darwin

package exec

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"testing"
)

func TestCloseProcessTreeAfterReap_JoinedZombieIdentity(t *testing.T) {
	cmd := exec.Command("true")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	zombieIdentity := errors.Join(fmt.Errorf("signal process group: %w", syscall.EPERM), syscall.ESRCH)
	if got := closeProcessTreeAfterReap(cmd, nil, zombieIdentity); got != nil {
		t.Fatalf("joined zombie identity = %v, want nil", got)
	}
	independent := errors.New("independent cleanup failure")
	if got := closeProcessTreeAfterReap(cmd, nil, errors.Join(zombieIdentity, independent)); !errors.Is(got, independent) {
		t.Fatalf("independent failure was lost: %v", got)
	}
}
