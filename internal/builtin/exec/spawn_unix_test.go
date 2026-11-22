//go:build unix

package exec

import (
	"context"
	"errors"
	"os"
	osexec "os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestUnixProcessTree_RetiresSignalsBeforeReap(t *testing.T) {
	for _, closeFailure := range []error{nil, syscall.EPERM} {
		entered, release := make(chan struct{}), make(chan struct{})
		var signalCalls atomic.Int32
		var reaped atomic.Bool
		cmd := &osexec.Cmd{Process: &os.Process{Pid: 42}}
		tree := &unixProcessTree{send: func(pid int, sig syscall.Signal) error {
			signalCalls.Add(1)
			if pid != -42 || reaped.Load() {
				t.Errorf("signal reached retired identity: pid=%d reaped=%v", pid, reaped.Load())
			}
			if sig == syscall.SIGTERM {
				close(entered)
				<-release
				return nil
			}
			if sig != syscall.SIGKILL {
				t.Errorf("unexpected signal %v", sig)
			}
			return closeFailure
		}}
		signalDone := make(chan error, 1)
		go func() { signalDone <- tree.signal(cmd, syscall.SIGTERM) }()
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("signal did not reach syscall boundary")
		}
		// The first signal holds the same lock required to retire the tree.
		// This is the interleaving that formerly allowed Wait to free the PID
		// between a liveness check and the actual negative-PID signal.
		if tree.mu.TryLock() {
			tree.mu.Unlock()
			t.Error("signal released ownership before completing its syscall")
		}
		closed := make(chan error, 1)
		go func() { closed <- tree.close(cmd) }()
		close(release)
		if err := <-signalDone; err != nil {
			t.Fatal(err)
		}
		var closeErr error
		select {
		case closeErr = <-closed:
		case <-time.After(5 * time.Second):
			t.Fatal("close did not join in-flight signal")
		}
		if !errors.Is(closeErr, closeFailure) {
			t.Fatalf("close=%v want=%v", closeErr, closeFailure)
		}
		reaped.Store(true)
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				if err := tree.signal(cmd, syscall.SIGTERM); !errors.Is(err, os.ErrProcessDone) {
					t.Errorf("late signal=%v", err)
				}
				if err := tree.kill(cmd); !errors.Is(err, os.ErrProcessDone) {
					t.Errorf("late kill=%v", err)
				}
				if err := tree.close(cmd); err != closeErr {
					t.Errorf("close result changed: %v != %v", err, closeErr)
				}
			})
		}
		wg.Wait()
		if got := signalCalls.Load(); got != 2 {
			t.Fatalf("signal syscalls=%d, want initial signal and pre-reap close only", got)
		}
	}
}

func TestChildProcess_RetiredTreeBeforeRecordedExit(t *testing.T) {
	for _, failure := range []error{nil, errors.New("tree close failed")} {
		signals := 0
		tree := &unixProcessTree{send: func(int, syscall.Signal) error { signals++; return failure }}
		cmd := &osexec.Cmd{Process: &os.Process{Pid: 42}}
		closeErr := tree.close(cmd)
		if !errors.Is(closeErr, failure) {
			t.Fatal(closeErr)
		}
		child := &ChildProcess{cmd: cmd, tree: tree, abort: make(chan struct{}), done: make(chan struct{})}
		if err := child.Signal("SIGTERM"); err != nil {
			t.Fatalf("retired public signal=%v", err)
		}
		if err := child.Kill(); err != nil {
			t.Fatalf("retired public kill=%v", err)
		}
		select {
		case <-child.abort:
		default:
			t.Fatal("kill did not abort pending drain")
		}
		if err := tree.kill(cmd); !errors.Is(err, os.ErrProcessDone) {
			t.Fatalf("Cmd.Cancel lost completion sentinel: %v", err)
		}
		if signals != 1 {
			t.Fatalf("retired tree received %d signal calls", signals)
		}
		child.recordExit(nil, closeErr)
		close(child.done)
		_, waitErr := child.WaitContext(context.Background())
		if !errors.Is(waitErr, failure) {
			t.Fatalf("recorded cleanup failure disappeared: %v", waitErr)
		}
	}
}

func TestWaitAndCloseProcessTree_FailedObservationAndGroupCloseKillsDirectChild(t *testing.T) {
	skipSlow(t)
	cmd := osexec.Command("sh", "-c", "read release")
	setProcAttr(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	observeErr := errors.New("observation unavailable")
	calls := 0
	tree := &unixProcessTree{send: func(int, syscall.Signal) error { calls++; return syscall.EPERM }}
	type outcome struct{ waitErr, closeErr error }
	finished := make(chan outcome, 1)
	go func() {
		w, c := waitAndCloseProcessTreeWithProbe(cmd, tree, func(*os.Process) (bool, error) { return false, observeErr })
		finished <- outcome{w, c}
	}()
	var got outcome
	select {
	case got = <-finished:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		<-finished
		t.Fatal("failed group close stranded the direct child")
	}
	if cmd.ProcessState == nil || !cmd.ProcessState.Sys().(syscall.WaitStatus).Signaled() || cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL || got.waitErr == nil {
		t.Fatalf("direct child was not reaped after fallback kill: state=%v err=%v", cmd.ProcessState, got.waitErr)
	}
	if !errors.Is(got.closeErr, observeErr) || !errors.Is(got.closeErr, syscall.EPERM) {
		t.Fatalf("fallback erased cleanup failure: %v", got.closeErr)
	}
	if err := tree.kill(cmd); !errors.Is(err, os.ErrProcessDone) || calls != 1 {
		t.Fatalf("retired group reopened: err=%v calls=%d", err, calls)
	}
}
