//go:build !windows

package pty

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/joeycumines/one-shot-man/internal/termmux/pty/procexit"
)

// T09: TestPTYSpawn_ForceKill_OrphanSurvival demonstrates that SIGKILL sent to a
// PTY process does NOT kill its children — they become orphans. This test proves
// the bug exists in the current implementation (before Setpgid fix).
//
// After the fix (T10), child processes should be killed along with the parent
// because they share a process group.
func TestPTYSpawn_ForceKill_OrphanSurvival(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow test in short mode")
	}

	t.Parallel()
	skipIfWindows(t)

	// Spawn a shell that:
	// 1. Starts a background sleep process
	// 2. Prints the background process PID
	// 3. Waits a moment for output to flush
	proc, err := Spawn(context.Background(), SpawnConfig{
		Command: buildChildPidProgram(t),
	})
	if err != nil {
		t.Fatalf("Spawn failed: %v", err)
	}
	defer proc.Close()

	// Read until we capture the child PID
	var output strings.Builder
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for CHILD_PID, got: %q", output.String())
		default:
		}
		data, readErr := readWithin(t, proc, 5*time.Second)
		if len(data) > 0 {
			output.Write(data)
		}
		if strings.Contains(output.String(), "CHILD_PID=") {
			break
		}
		if readErr != nil && len(data) == 0 {
			t.Fatalf("read error before CHILD_PID: %v, output so far: %q", readErr, output.String())
		}
	}

	raw := output.String()
	_, after, ok := strings.Cut(raw, "CHILD_PID=")
	if !ok {
		t.Fatalf("CHILD_PID not found in output: %q", raw)
	}
	pidStr := strings.TrimSpace(strings.SplitN(after, "\n", 2)[0])
	pidStr = strings.TrimFunc(pidStr, func(r rune) bool {
		return !('0' <= r && r <= '9')
	})
	childPID, err := strconv.Atoi(pidStr)
	if err != nil || childPID <= 0 {
		t.Fatalf("failed to parse child PID from %q: %v", pidStr, err)
	}
	t.Logf("Background child PID: %d", childPID)

	// Send SIGKILL to parent shell
	if err := proc.Signal("SIGKILL"); err != nil {
		t.Fatalf("Signal(SIGKILL) failed: %v", err)
	}

	// Wait for parent to die
	exitCh := make(chan struct{})
	go func() {
		proc.Wait()
		close(exitCh)
	}()
	select {
	case <-exitCh:
		t.Log("Parent shell exited after SIGKILL")
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for parent to exit after SIGKILL")
	}

	// Give kernel a moment to clean up
	time.Sleep(100 * time.Millisecond)

	// Check if child is still alive using signal 0.
	// With Setpgid fix (T10), the child should be killed along with parent.
	err = syscall.Kill(childPID, 0)
	if err == nil {
		// Child is still alive — this is a bug! Clean up and fail.
		_ = syscall.Kill(childPID, syscall.SIGKILL)
		t.Fatalf("ORPHAN BUG: Child PID %d still exists after parent SIGKILL — Setpgid fix not working", childPID)
	}
	t.Logf("✓ Child PID %d was killed along with parent (Setpgid fix working): %v", childPID, err)
}

// T059: Test that SIGSTOP/SIGCONT are parsed correctly on Unix.
func TestParseSignal_UnixExtensions(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"SIGSTOP", "SIGCONT"} {
		sig, err := parseSignal(name)
		if err != nil {
			t.Errorf("parseSignal(%q): unexpected error: %v", name, err)
		}
		if sig == nil {
			t.Errorf("parseSignal(%q): expected signal, got nil", name)
		}
		t.Logf("parseSignal(%q) = %v", name, sig)
	}
}

// observedCancellationContext exposes whether a child's cancellation observer
// has detached from its parent. Value intentionally does not reveal the
// embedded cancelCtx: context.AfterFunc must use the public AfterFunc contract.
type observedCancellationContext struct {
	context.Context
	stopped chan struct{}
	once    sync.Once
}

func (c *observedCancellationContext) Value(any) any { return nil }

func (c *observedCancellationContext) AfterFunc(callback func()) func() bool {
	stop := context.AfterFunc(c.Context, callback)
	return func() bool {
		stopped := stop()
		c.once.Do(func() { close(c.stopped) })
		return stopped
	}
}

func TestProcess_ContextObserverRetiresAfterReap(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a native PTY child")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	observed := &observedCancellationContext{Context: ctx, stopped: make(chan struct{})}
	proc, err := Spawn(observed, SpawnConfig{Command: "sh", Args: []string{"-c", "exit 7"}})
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Close()
	finished := make(chan struct{})
	var code int
	var waitErr error
	go func() {
		code, waitErr = proc.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("child did not finish")
	}
	if code != 7 || waitErr != nil {
		t.Fatalf("Wait = (%d, %v), want (7, nil)", code, waitErr)
	}
	select {
	case <-observed.stopped:
	default:
		t.Fatal("Wait published completion while its context observer remained registered")
	}
	cancel()
	if err := proc.Signal("SIGINT"); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("signal after recorded exit = %v, want os.ErrProcessDone", err)
	}
}

func TestProcess_SignalAfterReapCannotReachReusedGroup(t *testing.T) {
	if testing.Short() {
		t.Skip("runs isolated native child processes")
	}
	proc, err := Spawn(context.Background(), SpawnConfig{Command: "sh", Args: []string{"-c", "exit 0"}})
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Close()
	finished := make(chan struct{})
	go func() { _, _ = proc.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("child did not finish")
	}

	// Give the retired handle the PID of a second, test-owned process group.
	// This forces PID reuse without exhausting kernel PIDs or signaling any
	// host process. Signal 0 is harmless even if the regression returns.
	canary := exec.Command("sh", "-c", "read value")
	canary.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	input, err := canary.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if err := canary.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = canary.Process.Kill(); _ = canary.Wait() }()
	handle := proc.cmd.(*unixProcessHandle)
	handle.mu.Lock()
	handle.pid = canary.Process.Pid
	handle.mu.Unlock()
	if err := handle.Signal(syscall.Signal(0)); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("retired handle reached the replacement process group: %v", err)
	}
	if err := canary.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("test-owned replacement process is not alive: %v", err)
	}
}

func TestSpawn_PreCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	proc, err := Spawn(ctx, SpawnConfig{Command: "sh", Args: []string{"-c", "exit 0"}})
	if proc != nil {
		defer proc.Close()
		t.Fatal("Spawn started a child after cancellation")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Spawn error = %v, want context.Canceled", err)
	}
}

func TestProcess_ReaperSlaveCloseFailurePreservesExitStatus(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a native PTY child")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	proc, err := Spawn(ctx, SpawnConfig{Command: "sh", Args: []string{"-c", "read line; exit 0"}})
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Close()
	// The child blocks on input while the test invalidates only the parent's
	// retained slave descriptor. The reaper must preserve its resulting Close
	// error even though the child's own exit status is successful.
	proc.mu.Lock()
	slave := proc.ttyFile
	proc.mu.Unlock()
	if err := slave.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := proc.Write([]byte("finish\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-proc.done:
	case <-ctx.Done():
		t.Fatal("child did not finish")
	}
	code, waitErr := proc.Wait()
	if code != 0 || !errors.Is(waitErr, os.ErrClosed) {
		t.Fatalf("Wait = (%d, %v), want exit 0 with retained-slave close failure", code, waitErr)
	}
	if !strings.Contains(waitErr.Error(), "close retained slave") {
		t.Fatalf("close failure lacks operation context: %v", waitErr)
	}
	for range 2 {
		if err := proc.Close(); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("Close forgot the recorded reaper failure: %v", err)
		}
	}
}

func TestUnixWait_CleanupErrorsAndRetirement(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real child processes")
	}
	observerErr := errors.New("observation handle close failed")
	independentErr := errors.New("independent teardown failure")
	for _, tc := range []struct {
		name                   string
		observed               bool
		observeErr, killErr    error
		wantObserver, wantKill bool
	}{
		{name: "normal", observed: true},
		{name: "zombie_permission", observed: true, killErr: syscall.EPERM},
		{name: "observer_and_zombie_permission", observed: true, observeErr: observerErr, killErr: syscall.EPERM, wantObserver: true},
		{name: "other_signal_failure", observed: true, killErr: syscall.EACCES, wantKill: true},
		{name: "joined_signal_failure", observed: true, killErr: errors.Join(syscall.EPERM, independentErr), wantKill: true},
		{name: "observation_unavailable", observeErr: observerErr, wantObserver: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// This single child never leads a process group, so after reap
			// GroupAbsent observes genuine absence without a fake PID probe.
			cmd := exec.Command("sh", "-c", "exit 7")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			h := &unixProcessHandle{process: cmd.Process, pid: cmd.Process.Pid}
			defer cmd.Process.Release()
			calls := 0
			observe := func(p *os.Process) (bool, error) {
				ok, err := procexit.Observe(p)
				if !ok || err != nil {
					t.Fatalf("real observation=(%v,%v)", ok, err)
				}
				return tc.observed, tc.observeErr
			}
			waitErr, cleanupErr := h.wait(nil, observe, func(pid int, sig syscall.Signal) error {
				calls++
				if pid != -h.pid || sig != syscall.SIGKILL {
					t.Errorf("group signal=(%d,%v)", pid, sig)
				}
				return tc.killErr
			})
			status, ok := errors.AsType[*unixExitError](waitErr)
			if !ok || status.ExitCode() != 7 {
				t.Fatalf("status changed: %v", waitErr)
			}
			if errors.Is(cleanupErr, observerErr) != tc.wantObserver || (tc.wantKill && !errors.Is(cleanupErr, tc.killErr)) {
				t.Fatalf("cleanup=%v wantObserver=%v wantKill=%v", cleanupErr, tc.wantObserver, tc.wantKill)
			}
			if !tc.wantObserver && !tc.wantKill && cleanupErr != nil {
				t.Fatalf("unexpected cleanup=%v", cleanupErr)
			}
			if calls != 1 {
				t.Fatalf("signal calls=%d observed=%v", calls, tc.observed)
			}
			if err := h.Signal(syscall.SIGTERM); !errors.Is(err, os.ErrProcessDone) {
				t.Fatalf("retired signal=%v", err)
			}
			againWait, againCleanup := h.wait(nil, func(*os.Process) (bool, error) { t.Error("second wait observed a retired child"); return false, nil }, func(int, syscall.Signal) error { t.Error("second wait signaled a retired group"); return nil })
			if againWait != waitErr || againCleanup != cleanupErr {
				t.Fatal("recorded wait/cleanup changed")
			}
		})
	}
}

func groupFixtureFile(path string, timeout time.Duration) ([]byte, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil {
			return b, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		time.Sleep(5 * time.Millisecond)
	}
	return nil, fmt.Errorf("timed out waiting for %s", filepath.Base(path))
}

func TestProcessGroupChild(t *testing.T) {
	if len(os.Args) < 4 || os.Args[len(os.Args)-3] != "--" {
		return
	}
	role, dir := os.Args[len(os.Args)-2], os.Args[len(os.Args)-1]
	if role == "leader" {
		child := exec.Command(os.Args[0], "-test.run=^TestProcessGroupChild$", "--", "descendant", dir)
		// Default stdio is /dev/null. Inherit the process group, so neither
		// a PTY hangup nor pipe EOF is a proxy for descendant containment.
		if err := child.Start(); err != nil {
			os.Exit(21)
		}
		if _, err := groupFixtureFile(filepath.Join(dir, "exit-leader"), 10*time.Second); err != nil {
			_ = child.Process.Kill()
			_ = child.Wait()
			os.Exit(22)
		}
		os.Exit(0)
	}
	if role != "descendant" {
		os.Exit(23)
	}
	signal.Ignore(syscall.SIGHUP)
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		os.Exit(24)
	}
	_ = listener.SetDeadline(time.Now().Add(10 * time.Second))
	identity, _ := json.Marshal(struct {
		PID, PGID int
		Address   string
	}{os.Getpid(), syscall.Getpgrp(), listener.Addr().String()})
	if err := os.WriteFile(filepath.Join(dir, "ready.tmp"), identity, 0600); err != nil {
		os.Exit(25)
	}
	if err := os.Rename(filepath.Join(dir, "ready.tmp"), filepath.Join(dir, "ready")); err != nil {
		os.Exit(26)
	}
	conn, err := listener.AcceptTCP()
	if err != nil {
		os.Exit(27)
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	reader := bufio.NewReader(conn)
	for {
		request, err := reader.ReadString('\n')
		if err != nil || request == "stop\n" {
			os.Exit(0)
		}
		if err := os.WriteFile(filepath.Join(dir, "ack"), []byte(request), 0600); err != nil {
			os.Exit(28)
		}
		if _, err := io.WriteString(conn, request); err != nil {
			os.Exit(29)
		}
	}
}

func TestProcess_GroupExit(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real process-group descendants")
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	proc, err := Spawn(ctx, SpawnConfig{Command: os.Args[0], Args: []string{"-test.run=^TestProcessGroupChild$", "--", "leader", dir}, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Close()
	data, err := groupFixtureFile(filepath.Join(dir, "ready"), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var identity struct {
		PID, PGID int
		Address   string
	}
	if err := json.Unmarshal(data, &identity); err != nil {
		t.Fatal(err)
	}
	if identity.PGID != proc.Pid() {
		t.Fatalf("descendant escaped managed group: %+v leader=%d", identity, proc.Pid())
	}
	conn, err := net.DialTimeout("tcp", identity.Address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	defer func() {
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		_, _ = io.WriteString(conn, "stop\n")
		_, _ = io.Copy(io.Discard, conn)
	}()
	reader := bufio.NewReader(conn)
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, "before\n"); err != nil {
		t.Fatal(err)
	}
	if got, err := reader.ReadString('\n'); err != nil || got != "before\n" {
		t.Fatalf("descendant readiness=(%q,%v)", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "exit-leader"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	code, waitErr := proc.Wait()
	if code != 0 || waitErr != nil {
		t.Fatalf("leader=(%d,%v)", code, waitErr)
	}
	if err := proc.Close(); err != nil {
		t.Fatalf("close=%v", err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, "after-close\n"); err == nil {
		got, readErr := reader.ReadString('\n')
		if got != "" || readErr == nil || errors.Is(readErr, os.ErrDeadlineExceeded) {
			t.Fatalf("descendant remained usable after close: response=%q err=%v", got, readErr)
		}
	}
	ack, err := os.ReadFile(filepath.Join(dir, "ack"))
	if err != nil || string(ack) != "before\n" {
		t.Fatalf("descendant modified its work directory after close: %q err=%v", ack, err)
	}
}

func TestUnixWait_UnconfirmedGroupFailure(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a real process group")
	}
	for _, observed := range []bool{true, false} {
		cmd := exec.Command("sh", "-c", `sleep 30 & printf '%s\n' "$!"; read release; exit 7`)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		defer stdout.Close()
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		defer stdin.Close()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(stdout).ReadString('\n')
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatal(err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatal(err)
		}
		descendant, err := os.FindProcess(pid)
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatal(err)
		}
		// The injected kill never reaches this known test child. Retain its
		// process handle while it is alive and release it after explicit cleanup.
		defer func() { _ = descendant.Kill(); _ = descendant.Release() }()
		if pgid, err := syscall.Getpgid(pid); err != nil || pgid != cmd.Process.Pid {
			t.Fatalf("descendant pgid=%d err=%v", pgid, err)
		}
		if _, err := io.WriteString(stdin, "exit\n"); err != nil {
			t.Fatal(err)
		}
		h := &unixProcessHandle{process: cmd.Process, pid: cmd.Process.Pid}
		observeErr := errors.New("observation failed")
		calls := 0
		waitErr, cleanupErr := h.wait(nil, func(p *os.Process) (bool, error) {
			ok, err := procexit.Observe(p)
			if !ok || err != nil {
				t.Fatalf("native observe=(%v,%v)", ok, err)
			}
			if observed {
				return true, nil
			}
			return false, observeErr
		}, func(int, syscall.Signal) error { calls++; return syscall.EPERM })
		_ = cmd.Process.Release()
		status, ok := errors.AsType[*unixExitError](waitErr)
		if !ok || status.ExitCode() != 7 {
			t.Fatalf("direct status=%v", waitErr)
		}
		if !errors.Is(cleanupErr, syscall.EPERM) || !strings.Contains(cleanupErr.Error(), "still exists") || (!observed && !errors.Is(cleanupErr, observeErr)) {
			t.Fatalf("unconfirmed group cleanup disappeared: %v", cleanupErr)
		}
		if err := h.Signal(syscall.SIGKILL); !errors.Is(err, os.ErrProcessDone) || calls != 1 {
			t.Fatalf("retired group signaled: err=%v calls=%d", err, calls)
		}
	}
}

func TestUnixWait_ObservationAndGroupFailureKillsOwnedChild(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a real blocked child")
	}
	cmd := exec.Command("sh", "-c", "read release")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Release()
	h := &unixProcessHandle{process: cmd.Process, pid: cmd.Process.Pid}
	observeErr := errors.New("observation unavailable")
	type outcome struct{ waitErr, cleanupErr error }
	finished := make(chan outcome, 1)
	calls := 0
	go func() {
		w, c := h.wait(nil, func(*os.Process) (bool, error) { return false, observeErr }, func(int, syscall.Signal) error { calls++; return syscall.EPERM })
		finished <- outcome{w, c}
	}()
	var got outcome
	select {
	case got = <-finished:
	case <-time.After(5 * time.Second):
		h.mu.Lock()
		if !h.waitFinished {
			_ = h.process.Kill()
		}
		h.mu.Unlock()
		<-finished
		t.Fatal("failed group signal stranded the owned direct child")
	}
	status, ok := errors.AsType[*unixExitError](got.waitErr)
	if !ok || status.ExitCode() != 128+int(syscall.SIGKILL) {
		t.Fatalf("direct child status=%v", got.waitErr)
	}
	if !errors.Is(got.cleanupErr, observeErr) || !errors.Is(got.cleanupErr, syscall.EPERM) {
		t.Fatalf("fallback erased cleanup failure: %v", got.cleanupErr)
	}
	if err := h.Signal(syscall.SIGKILL); !errors.Is(err, os.ErrProcessDone) || calls != 1 {
		t.Fatalf("retired group reopened: err=%v calls=%d", err, calls)
	}
}
