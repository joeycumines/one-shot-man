//go:build darwin

package exec

import (
	osexec "os/exec"
	"syscall"
	"testing"

	"github.com/joeycumines/one-shot-man/internal/termmux/pty/procexit"
)

// TestWaitAndCloseProcessTree_CompletedZombieGroupEPERMAccepted pins the
// Darwin case where the owned child has exited but is still unreaped when its
// process group is retired. EPERM is the completed identity's equivalent of
// ESRCH and must not become a cleanup failure.
func TestWaitAndCloseProcessTree_CompletedZombieGroupEPERMAccepted(t *testing.T) {
	command, args := immediateExitCommand()
	cmd := osexec.Command(command, args...)
	setProcAttr(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	tree := &recordingTree{closeFn: func(*osexec.Cmd) error { return syscall.EPERM }}
	waitErr, closeErr := waitAndCloseProcessTreeWithProbe(cmd, tree, procexit.Observe)
	if waitErr != nil || closeErr != nil {
		t.Fatalf("wait=%v close=%v want nil for a completed zombie group", waitErr, closeErr)
	}
}
