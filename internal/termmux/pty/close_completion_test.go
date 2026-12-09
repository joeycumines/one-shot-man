package pty

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

type closeBarrierHandle struct {
	entered chan struct{}
	release chan struct{}
	term    int
	kill    int
}

func (*closeBarrierHandle) Wait() error { return nil }
func (*closeBarrierHandle) Pid() int    { return 1 }
func (h *closeBarrierHandle) Signal(signal os.Signal) error {
	if signal == syscall.SIGTERM {
		h.term++
		close(h.entered)
		<-h.release
	} else if signal == syscall.SIGKILL {
		h.kill++
	}
	return nil
}

func TestProcess_CloseSharesCompletion(t *testing.T) {
	for _, outcome := range []string{"exit_status", "wait_failure", "force_timeout", "file_close_failure"} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, w, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				defer w.Close()
				handle := &closeBarrierHandle{entered: make(chan struct{}), release: make(chan struct{})}
				proc := &Process{ptyFile: r, done: make(chan struct{}), cmd: handle,
					closeGracefulWait: time.Second, closeForceWait: time.Second}
				first, second := make(chan error, 1), make(chan error, 1)
				go func() { first <- proc.Close() }()
				<-handle.entered
				go func() { second <- proc.Close() }()
				synctest.Wait()
				var secondErr error
				early := false
				select {
				case secondErr = <-second:
					early = true
					t.Errorf("concurrent Close returned %v before termination finished", secondErr)
				default:
				}
				waitFailure := errors.New("reaper could not observe termination")
				if outcome != "force_timeout" {
					proc.mu.Lock()
					proc.exitCode = 17
					if outcome == "wait_failure" {
						proc.exitErr = waitFailure
					}
					proc.mu.Unlock()
					close(proc.done)
				}
				if outcome == "file_close_failure" {
					if err := r.Close(); err != nil {
						t.Fatal(err)
					}
				}
				close(handle.release)
				firstErr := <-first
				if !early {
					secondErr = <-second
				}
				switch outcome {
				case "exit_status":
					if firstErr != nil {
						t.Fatalf("nonzero exit became a close failure: %v", firstErr)
					}
					if code, err := proc.Wait(); code != 17 || err != nil {
						t.Fatalf("Close changed exit status: (%d, %v)", code, err)
					}
				case "wait_failure":
					if !errors.Is(firstErr, waitFailure) {
						t.Fatalf("Close hid unconfirmed termination: %v", firstErr)
					}
				case "force_timeout":
					var timeout *ErrForceKillTimeout
					if !errors.As(firstErr, &timeout) || handle.kill != 1 {
						t.Fatalf("Close = %v; force kills = %d", firstErr, handle.kill)
					}
				case "file_close_failure":
					if !errors.Is(firstErr, os.ErrClosed) {
						t.Fatalf("Close hid resource release failure: %v", firstErr)
					}
				}
				if secondErr != firstErr || proc.Close() != firstErr || handle.term != 1 {
					t.Fatal("Close did not share its original teardown result")
				}
			})
		})
	}
}

func TestProcess_HandleReleaseWaitOwnership(t *testing.T) {
	for _, closeFirst := range []bool{false, true} {
		for _, releaseFails := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				proc := &Process{done: make(chan struct{}), exitCode: 17,
					closeGracefulWait: time.Second, closeForceWait: time.Second,
					cmd: &closeSignalHandle{signal: func(os.Signal) error { return nil }}}
				var wantErr error
				if releaseFails {
					wantErr = errors.New("handle release failed")
				}
				calls := 0
				proc.processRelease = func() error {
					if !proc.mu.TryLock() {
						t.Error("native handle release ran under Process.mu")
					} else {
						proc.mu.Unlock()
					}
					calls++
					return wantErr
				}
				if closeFirst {
					var timeout *ErrForceKillTimeout
					if err := proc.Close(); !errors.As(err, &timeout) || calls != 0 {
						t.Fatalf("Close released a handle still owned by Wait: calls=%d err=%v", calls, err)
					}
				}
				proc.finishWait()
				if code, err := proc.Wait(); code != 17 || !errors.Is(err, wantErr) {
					t.Fatalf("native release lost status or cleanup error: (%d, %v)", code, err)
				}
				if !closeFirst {
					if err := proc.Close(); !errors.Is(err, wantErr) {
						t.Fatalf("Close lost the reaper's release error: %v", err)
					}
				}
				if calls != 1 {
					t.Fatalf("native handle released %d times", calls)
				}
			})
		}
	}
}

type closeSignalHandle struct {
	signal func(os.Signal) error
}

func (*closeSignalHandle) Wait() error { return nil }
func (*closeSignalHandle) Pid() int    { return 1 }
func (h *closeSignalHandle) Signal(signal os.Signal) error {
	return h.signal(signal)
}

func TestProcess_CloseAbortsSeparateOutputBeforeSignal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		output, outputWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer outputWriter.Close()
		inputReader, input, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer inputReader.Close()
		proc := &Process{ptyFile: output, writeFile: input, done: make(chan struct{}),
			closeGracefulWait: time.Second, closeForceWait: time.Second}
		proc.cmd = &closeSignalHandle{signal: func(signal os.Signal) error {
			if signal != syscall.SIGTERM {
				t.Errorf("unexpected signal: %v", signal)
			}
			if _, err := output.Stat(); err == nil {
				t.Errorf("output was not closed before console signaling")
			}
			if _, err := input.Stat(); err != nil {
				t.Errorf("input was released before console shutdown: %v", err)
			}
			proc.finishWait()
			return nil
		}}
		if err := proc.Close(); err != nil {
			t.Fatalf("Close failed or closed output twice: %v", err)
		}
		// A closed *os.File fails Stat with a platform-specific error: Unix
		// reports os.ErrClosed, while Windows reports an invalid-handle
		// *PathError that errors.Is(err, os.ErrClosed) does not match. Any
		// Stat error therefore means the file was released.
		if _, err := input.Stat(); err == nil {
			t.Fatalf("Close retained input")
		}
		if err := proc.Close(); err != nil {
			t.Fatalf("repeated Close changed its result: %v", err)
		}
	})
}

func TestProcess_CloseSignalErrors(t *testing.T) {
	signalFailure := errors.New("termination request failed")
	waitFailure := errors.New("termination could not be observed")
	completedError := syscall.ESRCH
	var completedWant error
	if runtime.GOOS == "windows" {
		completedError = syscall.Errno(5) // TerminateJobObject access denied is not benign.
		completedWant = completedError
	}
	for _, tc := range []struct {
		name          string
		termErr       error
		killErr       error
		waitErr       error
		finish        os.Signal
		wantSignalErr error
	}{
		{name: "term_failure", termErr: signalFailure, finish: syscall.SIGTERM, wantSignalErr: signalFailure},
		{name: "kill_failure", killErr: signalFailure, finish: syscall.SIGKILL, wantSignalErr: signalFailure},
		{name: "completed_process", termErr: os.ErrProcessDone, finish: syscall.SIGTERM},
		{name: "completed_platform_status", termErr: completedError, finish: syscall.SIGTERM, wantSignalErr: completedWant},
		{name: "unconfirmed_process", termErr: os.ErrProcessDone, waitErr: waitFailure, finish: syscall.SIGTERM, wantSignalErr: os.ErrProcessDone},
		{name: "unconfirmed_platform_status", termErr: completedError, waitErr: waitFailure, finish: syscall.SIGTERM, wantSignalErr: completedError},
		{name: "failed_force_signal_timeout", killErr: signalFailure, wantSignalErr: signalFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				proc := &Process{done: make(chan struct{}), exitCode: 17, exitErr: tc.waitErr,
					closeGracefulWait: time.Second, closeForceWait: time.Second}
				proc.cmd = &closeSignalHandle{signal: func(signal os.Signal) error {
					if signal == tc.finish {
						proc.finishWait()
					}
					if signal == syscall.SIGTERM {
						return tc.termErr
					}
					return tc.killErr
				}}
				err := proc.Close()
				if tc.wantSignalErr != nil && !errors.Is(err, tc.wantSignalErr) {
					t.Fatalf("Close hid signal error %v: %v", tc.wantSignalErr, err)
				}
				if tc.waitErr != nil && !errors.Is(err, tc.waitErr) {
					t.Fatalf("Close hid wait failure: %v", err)
				}
				if tc.finish == nil {
					var timeout *ErrForceKillTimeout
					if !errors.As(err, &timeout) {
						t.Fatalf("Close hid force timeout: %v", err)
					}
				} else if tc.wantSignalErr == nil && tc.waitErr == nil && err != nil {
					t.Fatalf("confirmed process-exit signal became a close failure: %v", err)
				}
				if again := proc.Close(); again != err {
					t.Fatal("Close changed its recorded signal/wait result")
				}
			})
		})
	}
}
