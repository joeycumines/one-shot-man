package exec

import (
	"errors"
	"os"
	osexec "os/exec"
	"testing"

	"github.com/joeycumines/one-shot-man/internal/termmux/pty/procexit"
)

// recordingTree records teardown without signaling a real process. Its
// callbacks verify ownership ordering independently of the command's status.
type recordingTree struct {
	closed  int
	closeFn func(*osexec.Cmd) error
}

func (*recordingTree) attach(*osexec.Cmd) error            { return nil }
func (*recordingTree) kill(*osexec.Cmd) error              { return nil }
func (*recordingTree) signal(*osexec.Cmd, os.Signal) error { return nil }
func (r *recordingTree) close(cmd *osexec.Cmd) error {
	r.closed++
	if r.closeFn != nil {
		return r.closeFn(cmd)
	}
	return nil
}

func TestWaitAndCloseProcessTree_ObservedExitClosesBeforeReap(t *testing.T) {
	skipSlow(t)
	for _, code := range []int{0, 7} {
		command, args := exitCodeCommand(code)
		cmd := osexec.Command(command, args...)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		tree := &recordingTree{closeFn: func(cmd *osexec.Cmd) error {
			if cmd.ProcessState != nil {
				t.Error("tree close ran after reap")
			}
			return nil
		}}
		waitErr, closeErr := waitAndCloseProcessTreeWithProbe(cmd, tree, procexit.Observe)
		if closeErr != nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code {
			t.Fatalf("state=%v wait=%v close=%v", cmd.ProcessState, waitErr, closeErr)
		}
		if (waitErr != nil) != (code != 0) || tree.closed != 1 {
			t.Fatalf("wait=%v close calls=%d", waitErr, tree.closed)
		}
	}
}

func TestWaitAndCloseProcessTree_ObservationCleanupFailurePreserved(t *testing.T) {
	skipSlow(t)
	command, args := immediateExitCommand()
	cmd := osexec.Command(command, args...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	observerCloseErr := errors.New("close observation handle failed")
	probe := func(process *os.Process) (bool, error) {
		observed, err := procexit.Observe(process)
		return observed, errors.Join(err, observerCloseErr)
	}
	tree := &recordingTree{}
	waitErr, closeErr := waitAndCloseProcessTreeWithProbe(cmd, tree, probe)
	if waitErr != nil || !errors.Is(closeErr, observerCloseErr) || tree.closed != 1 {
		t.Fatalf("wait=%v close=%v calls=%d", waitErr, closeErr, tree.closed)
	}
}
