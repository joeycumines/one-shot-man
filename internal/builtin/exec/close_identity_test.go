package exec

import (
	"errors"
	"os"
	osexec "os/exec"
	"runtime"
	"syscall"
	"testing"

	"github.com/joeycumines/one-shot-man/internal/termmux/pty/procexit"
)

// Once Wait releases a Unix leader PID, a destructive retry can target a
// replacement group. Only read-only absence may resolve a zombie-only EPERM.
func TestWaitAndCloseProcessTree_PermissionFailureNeverRetriesAfterReap(t *testing.T) {
	skipSlow(t)
	if runtime.GOOS == "windows" {
		t.Skip("Unix process-group ownership")
	}
	independentErr := errors.New("independent close failure")
	for _, tc := range []struct {
		name                 string
		observeErr, closeErr error
		wantIndependent      bool
	}{
		{name: "absent_group", closeErr: syscall.EPERM},
		{name: "observer_close_error", observeErr: independentErr, closeErr: syscall.EPERM, wantIndependent: true},
		{name: "joined_close_error", closeErr: errors.Join(syscall.EPERM, independentErr), wantIndependent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command, args := immediateExitCommand()
			cmd := osexec.Command(command, args...)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			tree := &recordingTree{closeFn: func(cmd *osexec.Cmd) error {
				if cmd.ProcessState != nil {
					t.Error("destructive close attempted after reap")
				}
				return tc.closeErr
			}}
			probe := func(process *os.Process) (bool, error) {
				observed, err := procexit.Observe(process)
				return observed, errors.Join(err, tc.observeErr)
			}
			waitErr, closeErr := waitAndCloseProcessTreeWithProbe(cmd, tree, probe)
			if waitErr != nil || tree.closed != 1 || errors.Is(closeErr, independentErr) != tc.wantIndependent {
				t.Fatalf("wait=%v close=%v calls=%d", waitErr, closeErr, tree.closed)
			}
			if !tc.wantIndependent && closeErr != nil {
				t.Fatalf("absent group: %v", closeErr)
			}
		})
	}
}

func TestWaitAndCloseProcessTree_ObservationFailureClosesBeforeReap(t *testing.T) {
	skipSlow(t)
	if runtime.GOOS == "windows" {
		t.Skip("Windows owns a stable job after reap")
	}
	for _, probeErr := range []error{nil, errors.New("pre-reap observation failed")} {
		command, args := immediateExitCommand()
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
		waitErr, closeErr := waitAndCloseProcessTreeWithProbe(cmd, tree, func(*os.Process) (bool, error) { return false, probeErr })
		if waitErr != nil || closeErr == nil || tree.closed != 1 || (probeErr != nil && !errors.Is(closeErr, probeErr)) {
			t.Fatalf("wait=%v close=%v calls=%d", waitErr, closeErr, tree.closed)
		}
	}
}
