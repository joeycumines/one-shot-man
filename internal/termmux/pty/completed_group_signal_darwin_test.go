//go:build darwin

package pty

import (
	"os/exec"
	"syscall"
	"testing"

	"github.com/joeycumines/one-shot-man/internal/termmux/pty/procexit"
)

// TestUnixProcessHandle_CompletedZombieSignalAcceptsEPERM pins the signal
// boundary used by Close and context cancellation: Darwin reports EPERM when
// signaling a group whose leader has exited but is still unreaped. The handle
// holds mu, so the read-only identity check cannot race a wait4 release.
func TestUnixProcessHandle_CompletedZombieSignalAcceptsEPERM(t *testing.T) {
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
	observed, observeErr := procexit.Observe(cmd.Process)
	if observeErr != nil || !observed {
		t.Fatalf("Observe=(%v,%v)", observed, observeErr)
	}
	h := &unixProcessHandle{process: cmd.Process, pid: cmd.Process.Pid}
	if err := h.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("completed zombie group signal = %v, want nil", err)
	}
	if err := h.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("repeated completed zombie group signal = %v, want nil", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := h.Signal(syscall.SIGTERM); err == nil {
		t.Fatal("reaped group signal unexpectedly succeeded")
	}
}
