//go:build darwin

package procexit

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// TestGroupAbsent_ZombieGroupEPERM pins that a process group whose only member
// is an exited, unreaped leader's zombie counts as absent. Darwin answers EPERM
// (never ESRCH) for it, and a live member of the group would accept signal 0,
// so EPERM proves no live member remains. The unreaped leader produces the same
// kernel response as the reused-group-ID case: once the leader is reaped the ID
// can already belong to an unrelated group, which also answers EPERM and must
// not be reported against the old group.
func TestGroupAbsent_ZombieGroupEPERM(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exit 7")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	t.Cleanup(func() {
		// Reap the child. Its PID may then be reused, so nothing after this
		// point may query the group again.
		_ = cmd.Wait()
	})
	deadline := time.Now().Add(10 * time.Second)
	for syscall.Kill(-pid, 0) != syscall.EPERM {
		if time.Now().After(deadline) {
			t.Fatalf("child %d never became a zombie group leader", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := GroupAbsent(pid); err != nil {
		t.Fatalf("zombie-only group reported as present: %v", err)
	}
}
