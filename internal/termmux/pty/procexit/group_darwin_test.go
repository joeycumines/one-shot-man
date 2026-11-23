//go:build darwin

package procexit

import (
	"os/exec"
	"syscall"
	"testing"
)

// TestProcessGroupAbsentAfterExit pins Darwin's EPERM-from-zombie group
// identity: it is true only before the leader is reaped, never for a live
// child, and never after the PID is released.
func TestProcessGroupAbsentAfterExit(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exit 0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	if ProcessGroupAbsentAfterExit(cmd.Process) {
		t.Fatal("live child reported as an absent process group")
	}
	observed, err := Observe(cmd.Process)
	if err != nil || !observed {
		t.Fatalf("Observe=(%v,%v)", observed, err)
	}
	if !ProcessGroupAbsentAfterExit(cmd.Process) {
		t.Fatal("exited unreaped child did not report the Darwin zombie-group EPERM")
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if ProcessGroupAbsentAfterExit(nil) || ProcessGroupAbsentAfterExit(cmd.Process) {
		t.Fatal("released child reported as an absent process group")
	}
}
