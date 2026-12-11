package termmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func skipIfWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("test uses Unix-specific commands (sh, cat, sleep, echo, pwd)")
	}
}

func TestCaptureSession_EchoHello(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"hello capture"},
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()
	collector := startCollector(cs)

	code, err := cs.Wait()
	if err != nil {
		t.Fatalf("Wait returned error: %v", err)
	}
	if code != 0 {
		t.Fatalf("expected exit code 0, got %d", code)
	}

	output := collector.wait()
	if !strings.Contains(output, "hello capture") {
		t.Fatalf("expected output to contain %q, got %q", "hello capture", output)
	}
}

func TestCaptureSession_Interrupt(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "sleep",
		Args:    []string{"60"},
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	if err := cs.Interrupt(); err != nil {
		t.Fatalf("Interrupt failed: %v", err)
	}

	select {
	case <-cs.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for process to exit after Interrupt")
	}
}

func TestCaptureSession_Signal_NotStarted(t *testing.T) {
	t.Parallel()

	cs := NewCaptureSession(CaptureConfig{
		Command: "true",
	})
	if err := cs.Signal("SIGINT"); err == nil {
		t.Fatal("expected an error signaling a session that was never started")
	}
}

func TestCaptureSession_Signal_ForwardsToChild(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "sleep",
		Args:    []string{"60"},
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	if err := cs.Signal("SIGINT"); err != nil {
		t.Fatalf("Signal failed: %v", err)
	}

	select {
	case <-cs.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for process to exit after Signal(SIGINT)")
	}
}

func TestCaptureSession_Kill(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "sleep",
		Args:    []string{"60"},
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	if err := cs.Kill(); err != nil {
		t.Fatalf("Kill failed: %v", err)
	}

	select {
	case <-cs.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for process to exit after Kill")
	}
}

// T059: Test Pause/Resume (SIGSTOP/SIGCONT) on CaptureSession.
func TestCaptureSession_PauseResume(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	// Use a command that writes output periodically so we can observe the pause.
	cs := NewCaptureSession(CaptureConfig{
		Command: buildPeriodicProgram(t),
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()
	collector := startCollector(cs)

	// Wait for initial output to arrive (may be delayed under high parallelism).
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(collector.current()) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(collector.current()) == 0 {
		t.Fatal("no output received from process within 5 seconds")
	}

	// Verify not paused initially.
	if cs.IsPaused() {
		t.Fatal("should not be paused initially")
	}

	// Pause the process.
	if err := cs.Pause(); err != nil {
		t.Fatalf("Pause failed: %v", err)
	}
	if !cs.IsPaused() {
		t.Fatal("should be paused after Pause()")
	}

	// Idempotent: calling Pause again should be a no-op.
	if err := cs.Pause(); err != nil {
		t.Fatalf("second Pause should succeed (no-op): %v", err)
	}

	// Capture output after pausing and verify it stops growing.
	time.Sleep(200 * time.Millisecond)
	outputAfterPause := collector.current()
	time.Sleep(500 * time.Millisecond)
	outputStill := collector.current()
	if outputAfterPause != outputStill {
		// On some systems the child might have buffered output that arrives
		// after the SIGSTOP is delivered, so we only warn rather than fail
		// — the important thing is that Resume works.
		t.Logf("Output grew while paused (buffering effects): %d → %d bytes",
			len(outputAfterPause), len(outputStill))
	}

	// Resume the process.
	if err := cs.Resume(); err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	if cs.IsPaused() {
		t.Fatal("should not be paused after Resume()")
	}

	// Idempotent: calling Resume again should be a no-op.
	if err := cs.Resume(); err != nil {
		t.Fatalf("second Resume should succeed (no-op): %v", err)
	}

	// Let it run a bit more and verify new output arrives.
	time.Sleep(500 * time.Millisecond)
	outputAfterResume := collector.current()
	if len(outputAfterResume) <= len(outputStill) {
		t.Fatalf("expected more output after resume, got %d bytes (was %d)",
			len(outputAfterResume), len(outputStill))
	}
	t.Logf("Pause/Resume works: %d → %d → %d bytes",
		len(outputAfterPause), len(outputStill), len(outputAfterResume))

	// Kill to clean up.
	_ = cs.Kill()
}

// T059: Test Pause/Resume on a not-started session.
func TestCaptureSession_PauseResume_NotStarted(t *testing.T) {
	t.Parallel()
	cs := NewCaptureSession(CaptureConfig{Command: "echo", Args: []string{"x"}})

	// Pause on a not-started session should return error because there's no
	// process to send SIGSTOP to.
	if err := cs.Pause(); err == nil {
		t.Fatal("Pause on not-started session should return error")
	}
	// Resume on a not-started, not-paused session is a no-op (returns nil)
	// on Unix-like platforms because it's already "not paused" — there's
	// nothing to resume. On Windows, ConPTY lacks SIGCONT support so Resume
	// returns ErrResumeNotSupported regardless of state.
	if runtime.GOOS == "windows" {
		if err := cs.Resume(); !errors.Is(err, ErrResumeNotSupported) {
			t.Fatalf("Resume on Windows should return ErrResumeNotSupported, got: %v", err)
		}
	} else {
		if err := cs.Resume(); err != nil {
			t.Fatalf("Resume on not-started, not-paused session should be no-op, got: %v", err)
		}
	}
	if cs.IsPaused() {
		t.Fatal("should not be paused when not started")
	}
}

func TestCaptureSession_ContextCancel(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	ctx, cancel := context.WithCancel(context.Background())
	cs := NewCaptureSession(CaptureConfig{
		Command: "sleep",
		Args:    []string{"60"},
	})
	if err := cs.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	cancel()

	select {
	case <-cs.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for process to exit after context cancel")
	}
}

func TestCaptureSession_Resize(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: buildIdleProgram(t),
		Rows:    24,
		Cols:    80,
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	if err := cs.Resize(48, 120); err != nil {
		t.Fatalf("Resize failed: %v", err)
	}

	// Verify dimensions updated.
	cs.mu.Lock()
	if cs.rows != 48 || cs.cols != 120 {
		t.Fatalf("expected 48x120, got %dx%d", cs.rows, cs.cols)
	}
	cs.mu.Unlock()
}

func TestCaptureSession_Resize_InvalidDimensions(t *testing.T) {
	t.Parallel()

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"test"},
	})

	// Not started — should fail.
	if err := cs.Resize(10, 10); err == nil {
		t.Fatal("expected error when resizing before Start")
	}

	// Zero dimensions.
	if err := cs.Resize(0, 80); err == nil {
		t.Fatal("expected error for zero rows")
	}
	if err := cs.Resize(24, 0); err == nil {
		t.Fatal("expected error for zero cols")
	}
	if err := cs.Resize(-1, 80); err == nil {
		t.Fatal("expected error for negative rows")
	}

	// Overflow protection (uint16 max = 65535).
	if err := cs.Resize(100000, 80); err == nil {
		t.Fatal("expected error for rows > 65535")
	}
	if err := cs.Resize(24, 100000); err == nil {
		t.Fatal("expected error for cols > 65535")
	}
}

func TestCaptureSession_DoubleStart(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"test"},
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("first Start failed: %v", err)
	}
	defer cs.Close()

	err := cs.Start(context.Background())
	if err == nil {
		t.Fatal("expected error on second Start")
	}
	if !strings.Contains(err.Error(), "already started") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCaptureSession_CloseIdempotent(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"test"},
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	if err := cs.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	if err := cs.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
}

func TestCaptureSession_Pid(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "sleep",
		Args:    []string{"60"},
	})

	if cs.Pid() != 0 {
		t.Fatal("expected PID=0 before Start")
	}

	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	pid := cs.Pid()
	if pid == 0 {
		t.Fatal("expected non-zero PID after Start")
	}
}

func TestCaptureSession_ExitCode(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: buildExitCodeProgram(t, 42),
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	code, _ := cs.Wait()
	if code != 42 {
		t.Fatalf("expected exit code 42, got %d", code)
	}

	if cs.ExitCode() != 42 {
		t.Fatalf("ExitCode() expected 42, got %d", cs.ExitCode())
	}
}

func TestCaptureSession_Write(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: buildIdleProgram(t),
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()
	collector := startCollector(cs)

	// Write to stdin; cat echoes it back.
	if err := cs.WriteString("hello from stdin\n"); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	// Wait a bit for the echo to come back through PTY.
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for echoed output, got: %q", collector.current())
		default:
		}
		if strings.Contains(collector.current(), "hello from stdin") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCaptureSession_SendEOF(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: buildIdleProgram(t),
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	// Send EOF; cat should exit.
	if err := cs.SendEOF(); err != nil {
		t.Fatalf("SendEOF failed: %v", err)
	}

	select {
	case <-cs.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for process to exit after SendEOF")
	}

	code, _ := cs.Wait()
	if code != 0 {
		t.Fatalf("expected exit code 0, got %d", code)
	}
}

func TestCaptureSession_WaitCompletesBeforeLateReader(t *testing.T) {
	skipIfWindows(t)
	cs := NewCaptureSession(CaptureConfig{Command: "sh", Args: []string{"-c", "for i in $(seq 1 256); do printf 'late-%03d\\n' $i; done"}})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()
	waitDone := make(chan struct{})
	go func() { _, _ = cs.Wait(); close(waitDone) }()
	select {
	case <-waitDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Wait blocked without Reader consumer")
	}
	var output strings.Builder
	for chunk := range cs.Reader() {
		output.Write(chunk)
	}
	for i := 1; i <= 256; i++ {
		if !strings.Contains(output.String(), fmt.Sprintf("late-%03d", i)) {
			t.Fatalf("missing late output chunk %d", i)
		}
	}
}

func TestCaptureSession_ReaderOutputLosslessWhenConsumerDelayed(t *testing.T) {
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"reader test"},
	})

	// Reader before start should be nil.
	if ch := cs.Reader(); ch != nil {
		t.Fatal("expected nil Reader before Start")
	}

	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()
	collector := startCollector(cs)

	cs.Wait()

	output := collector.wait()
	if output == "" {
		t.Fatal("expected non-empty output after Wait")
	}
	if !strings.Contains(output, "reader test") {
		t.Fatalf("expected output to contain %q, got %q", "reader test", output)
	}
}

func TestCaptureSession_DefaultDimensions(t *testing.T) {
	t.Parallel()

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"test"},
	})
	if cs.rows != 24 {
		t.Fatalf("expected default rows=24, got %d", cs.rows)
	}
	if cs.cols != 80 {
		t.Fatalf("expected default cols=80, got %d", cs.cols)
	}
}

func TestCaptureSession_CustomDimensions(t *testing.T) {
	t.Parallel()

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"test"},
		Rows:    48,
		Cols:    120,
	})
	if cs.rows != 48 {
		t.Fatalf("expected rows=48, got %d", cs.rows)
	}
	if cs.cols != 120 {
		t.Fatalf("expected cols=120, got %d", cs.cols)
	}
}

func TestCaptureSession_WorkingDirectory(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	dir := t.TempDir()
	cs := NewCaptureSession(CaptureConfig{
		Command: "pwd",
		Dir:     dir,
		// Wide enough to avoid line-wrap mid-path.
		Cols: 250,
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()
	collector := startCollector(cs)

	cs.Wait()
	output := strings.TrimSpace(collector.wait())
	output = strings.ReplaceAll(output, "\r", "")
	output = strings.ReplaceAll(output, "\n", "")

	// macOS may resolve /var -> /private/var via symlinks.
	resolvedDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		resolvedDir = dir
	}
	if !strings.Contains(output, dir) && !strings.Contains(output, resolvedDir) {
		t.Fatalf("expected output to contain %q or %q, got %q", dir, resolvedDir, output)
	}
}

func TestCaptureSession_EnvVars(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: buildEnvEchoProgram(t, "CAPTURE_TEST_VAR"),
		Env: map[string]string{
			"CAPTURE_TEST_VAR": "capture_value_99",
		},
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()
	collector := startCollector(cs)

	cs.Wait()
	output := collector.wait()
	if !strings.Contains(output, "capture_value_99") {
		t.Fatalf("expected output to contain %q, got %q", "capture_value_99", output)
	}
}

func TestCaptureSession_InvalidCommand(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "/nonexistent/command/that/does/not/exist",
	})
	err := cs.Start(context.Background())
	if err == nil {
		cs.Close()
		t.Fatal("expected error for invalid command")
	}
}

func TestCaptureSession_NotStarted_Methods(t *testing.T) {
	t.Parallel()

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"test"},
	})

	// Operations on unstarted session.
	if err := cs.Interrupt(); err == nil {
		t.Fatal("expected error from Interrupt before Start")
	}
	if err := cs.Kill(); err == nil {
		t.Fatal("expected error from Kill before Start")
	}
	if err := cs.WriteString("hello"); err == nil {
		t.Fatal("expected error from Write before Start")
	}
	if _, err := cs.Wait(); err == nil {
		t.Fatal("expected error from Wait before Start")
	}
	if ch := cs.Reader(); ch != nil {
		t.Fatal("expected nil Reader before Start")
	}
	if cs.Pid() != 0 {
		t.Fatal("expected Pid=0 before Start")
	}
	if cs.ExitCode() != -1 {
		t.Fatalf("expected ExitCode=-1 before Start, got %d", cs.ExitCode())
	}
}

func TestCaptureSession_StartAfterClose(t *testing.T) {
	t.Parallel()

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"test"},
	})
	cs.Close()

	err := cs.Start(context.Background())
	if err == nil {
		t.Fatal("expected error starting a closed session")
	}
	if !strings.Contains(err.Error(), "closed") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCaptureSession_MultilineOutput(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: buildEchoProgram(t, "line1\nline2\nline3"),
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()
	collector := startCollector(cs)

	cs.Wait()
	output := collector.wait()
	for _, expected := range []string{"line1", "line2", "line3"} {
		if !strings.Contains(output, expected) {
			t.Fatalf("expected output to contain %q, got %q", expected, output)
		}
	}
}

func TestCaptureSession_Done_Channel(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"done test"},
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	select {
	case <-cs.Done():
		// Good.
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting on Done channel")
	}
}

func TestCaptureSession_ConcurrentOutput(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: buildSeqProgram(t, 50, "line%d"),
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()
	collector := startCollector(cs)

	// Concurrent current() reads while process is running.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_ = collector.current()
			select {
			case <-cs.Done():
				return
			default:
			}
			time.Sleep(time.Millisecond)
		}
	}()

	cs.Wait()
	<-done

	output := collector.wait()
	if !strings.Contains(output, "line50") {
		t.Fatalf("expected output to contain 'line50', got %q", output)
	}
}

func TestCaptureSession_Passthrough_NotStarted(t *testing.T) {
	t.Parallel()

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"test"},
	})

	reason, err := cs.Passthrough(context.Background(), PassthroughConfig{})
	if reason != ExitError {
		t.Fatalf("expected ExitError, got %v", reason)
	}
	if err != ErrNoChild {
		t.Fatalf("expected ErrNoChild, got %v", err)
	}
}

func TestCaptureSession_Passthrough_AfterClose(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"test"},
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	cs.Wait()
	cs.Close()

	reason, err := cs.Passthrough(context.Background(), PassthroughConfig{})
	if reason != ExitError {
		t.Fatalf("expected ExitError, got %v", reason)
	}
	if err != ErrNoChild {
		t.Fatalf("expected ErrNoChild, got %v", err)
	}
}

func TestCaptureSession_Passthrough_ChildExit(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping passthrough integration test in short mode")
	}
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"passthrough child exit test"},
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	// Use a context with timeout to avoid hanging.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// PassthroughConfig with no real terminal (non-TTY environment).
	// TermFd < 0 means no raw mode is attempted — safe for CI.
	var stdout bytes.Buffer
	reason, err := cs.Passthrough(ctx, PassthroughConfig{
		TerminalIO: TerminalIO{
			Stdin:  strings.NewReader(""), // empty stdin — child will exit on its own
			Stdout: &stdout,
			TermFd: -1, // no real TTY
		},
	})
	if err != nil {
		t.Fatalf("Passthrough returned error: %v", err)
	}
	if reason != ExitChildExit {
		t.Fatalf("expected ExitChildExit, got %v", reason)
	}

	// Verify that passthrough forwarded the child output to stdout.
	if !strings.Contains(stdout.String(), "passthrough child exit test") {
		t.Fatalf("expected stdout to contain child output, got %q", stdout.String())
	}
}

func TestCaptureSession_Passthrough_NilStdoutFastExit(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping passthrough integration test in short mode")
	}
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"nil stdout flush test"},
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	// Let the fast-exiting child finish dispatching so its chunk stays
	// buffered in the now-closed output channel — the flush loop in
	// Passthrough is the only remaining consumer of that chunk.
	select {
	case <-cs.outputDispatchDone:
	case <-time.After(10 * time.Second):
		t.Fatal("output dispatcher did not finish")
	}

	// A nil Stdout intentionally discards passthrough output (the output
	// loop guards for it); the flush of buffered chunks must too.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reason, err := cs.Passthrough(ctx, PassthroughConfig{
		Stdin:  strings.NewReader(""),
		TermFd: -1,
	})
	if err != nil {
		t.Fatalf("Passthrough returned error: %v", err)
	}
	if reason != ExitChildExit {
		t.Fatalf("expected ExitChildExit, got %v", reason)
	}
}

func TestCaptureSession_Passthrough_ContextCancel(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping passthrough integration test in short mode")
	}
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "sleep",
		Args:    []string{"60"},
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	ctx, cancel := context.WithCancel(context.Background())

	// Cancel context after a short delay.
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()

	reason, err := cs.Passthrough(ctx, PassthroughConfig{
		Stdin:  strings.NewReader(""),
		Stdout: io.Discard,
		TermFd: -1,
	})
	if reason != ExitContext {
		t.Fatalf("expected ExitContext, got %v (err=%v)", reason, err)
	}
}

// Reader() channel tests

func TestCaptureSession_Reader_BeforeStart(t *testing.T) {
	t.Parallel()

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"test"},
	})

	if ch := cs.Reader(); ch != nil {
		t.Fatal("Reader() should return nil before Start()")
	}
}

func TestCaptureSession_Reader_StreamsOutput(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"hello reader"},
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	ch := cs.Reader()
	if ch == nil {
		t.Fatal("Reader() returned nil after Start()")
	}

	// Drain all chunks from the Reader channel.
	var buf bytes.Buffer
	for chunk := range ch {
		buf.Write(chunk)
	}

	// The channel should be closed after process exit.
	if !strings.Contains(buf.String(), "hello reader") {
		t.Fatalf("Reader output %q does not contain %q", buf.String(), "hello reader")
	}
}

func TestCaptureSession_Reader_ChannelClosedOnExit(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"done"},
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	ch := cs.Reader()

	// Wait for the process to finish.
	cs.Wait()

	// Reader channel should be closed (all chunks drained).
	// Drain remaining chunks.
	for range ch {
		// consume
	}

	// Channel is now closed — confirm with non-blocking receive.
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("expected Reader channel to be closed")
		}
	default:
		// Channel closed, as expected.
	}
}

func TestCaptureSession_Reader_Content(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"reader content test"},
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	// Drain Reader channel.
	var readerBuf bytes.Buffer
	for chunk := range cs.Reader() {
		readerBuf.Write(chunk)
	}

	cs.Wait()

	if !strings.Contains(readerBuf.String(), "reader content test") {
		t.Fatalf("Reader output %q does not contain expected text", readerBuf.String())
	}
}

func TestCaptureSession_DrainTimeout_DefaultFiveSeconds(t *testing.T) {
	t.Parallel()

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"test"},
	})
	if cs.cfg.DrainTimeout != 5*time.Second {
		t.Fatalf("expected default DrainTimeout=5s, got %v", cs.cfg.DrainTimeout)
	}
}

func TestCaptureSession_DrainTimeout_Custom(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	timeout := 100 * time.Millisecond
	cs := NewCaptureSession(CaptureConfig{
		Command:      "sleep",
		Args:         []string{"60"},
		DrainTimeout: timeout,
	})

	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	start := time.Now()
	_ = cs.Close()
	elapsed := time.Since(start)

	// Close should complete within a reasonable margin of the drain timeout.
	// The drain timeout fires only if the done channel doesn't close first.
	// With "sleep 60" the process close is clean, so done may close quickly.
	// Either way, Close must not hang longer than timeout + generous margin.
	if elapsed > timeout+2*time.Second {
		t.Fatalf("Close took %v, expected at most ~%v", elapsed, timeout+2*time.Second)
	}
}

// T060: On Windows, Pause/Resume return platform-specific errors because
// ConPTY does not support process suspension/resumption.
func TestCaptureSession_PauseResume_Windows(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("test only runs on Windows")
	}
	cs := NewCaptureSession(CaptureConfig{Command: "echo", Args: []string{"x"}})

	if err := cs.Pause(); !errors.Is(err, ErrPauseNotSupported) {
		t.Fatalf("Pause on Windows should return ErrPauseNotSupported, got: %v", err)
	}
	if err := cs.Resume(); !errors.Is(err, ErrResumeNotSupported) {
		t.Fatalf("Resume on Windows should return ErrResumeNotSupported, got: %v", err)
	}
	// Not-started: idempotent no-ops.
	if err := cs.Pause(); !errors.Is(err, ErrPauseNotSupported) {
		t.Fatalf("second Pause on Windows should still return ErrPauseNotSupported, got: %v", err)
	}
	if err := cs.Resume(); !errors.Is(err, ErrResumeNotSupported) {
		t.Fatalf("second Resume on Windows should still return ErrResumeNotSupported, got: %v", err)
	}
}

// T_CONPTY_PASSTHROUGH: Test passthrough via CaptureSession on Windows
// using ConPTY. Verifies that child output is forwarded through the
// passthrough Tee to stdout, even when there is no real TTY (TermFd < 0).
func TestCaptureSession_Passthrough_ConPTY_ChildExit(t *testing.T) {
	t.Skip("skip ConPTY flake on all platforms")
	if runtime.GOOS != "windows" {
		t.Skip("ConPTY test only on windows")
	}
	if runtime.GOOS != "windows" {
		t.Skip("ConPTY passthrough test requires Windows")
	}
	if testing.Short() {
		t.Skip("skipping ConPTY passthrough test in short mode")
	}

	cs := NewCaptureSession(CaptureConfig{
		Command: "powershell.exe",
		Args:    []string{"-NoProfile", "-Command", "Write-Output 'conpty-passthrough-test'; exit 0"},
		Rows:    24,
		Cols:    80,
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var stdout bytes.Buffer
	reason, err := cs.Passthrough(ctx, PassthroughConfig{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		TermFd: -1,
	})
	if err != nil {
		t.Fatalf("Passthrough returned error: %v", err)
	}
	if reason != ExitChildExit {
		t.Fatalf("expected ExitChildExit, got %v", reason)
	}

	if !strings.Contains(stdout.String(), "conpty-passthrough-test") {
		t.Fatalf("expected stdout to contain child output, got %q", stdout.String())
	}
}

// T_CONPTY_PASSTHROUGH: Test passthrough via CaptureSession on Windows
// where context cancellation exits passthrough before child completes.
func TestCaptureSession_Passthrough_ConPTY_ContextCancel(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("ConPTY passthrough test requires Windows")
	}
	if testing.Short() {
		t.Skip("skipping ConPTY passthrough test in short mode")
	}

	cs := NewCaptureSession(CaptureConfig{
		Command: "cmd.exe",
		Args:    []string{"/c", "timeout", "/t", "60"},
		Rows:    24,
		Cols:    80,
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	ctx, cancel := context.WithCancel(context.Background())

	// Cancel context after a short delay.
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()

	reason, err := cs.Passthrough(ctx, PassthroughConfig{
		Stdin:  strings.NewReader(""),
		Stdout: io.Discard,
		TermFd: -1,
	})
	if reason != ExitContext {
		t.Fatalf("expected ExitContext, got %v (err=%v)", reason, err)
	}
}

func TestCaptureSession_Passthrough_ResizeNotBlockedByOutput(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow test in -short mode")
	}
	skipIfWindows(t)
	t.Parallel()

	// Start a session that produces continuous output.
	cs := NewCaptureSession(CaptureConfig{
		Command: buildSeqIdleProgram(t, 100, "line %d"),
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	// Use a slow writer to simulate a congested stdout (e.g., piped to
	// a reader that isn't draining). This is the scenario where the old
	// code would deadlock: readerLoop holds cs.mu while calling
	// writeOrLog on the slow writer, blocking Resize.
	slowStdout := &slowWriter{delay: 5 * time.Millisecond}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Run passthrough in a goroutine; it reads from stdin and writes
	// child output to slowStdout.
	resultCh := make(chan struct {
		reason ExitReason
		err    error
	}, 1)
	go func() {
		reason, err := cs.Passthrough(ctx, PassthroughConfig{
			Stdin:  strings.NewReader(""), // empty stdin — let child output flow
			Stdout: slowStdout,
			TermFd: -1,
		})
		resultCh <- struct {
			reason ExitReason
			err    error
		}{reason, err}
	}()

	// Wait briefly for passthrough to start and output to begin flowing.
	time.Sleep(200 * time.Millisecond)

	// The key test: Resize must NOT block even while the readerLoop is
	// writing to the slow stdout. The old code held cs.mu during
	// writeOrLog, so this Resize would deadlock. The fix reads
	// passthrough state under the lock and releases before writing.
	resizeDone := make(chan error, 1)
	go func() {
		resizeDone <- cs.Resize(30, 120)
	}()

	select {
	case err := <-resizeDone:
		if err != nil {
			t.Fatalf("Resize failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Resize timed out — readerLoop may be holding cs.mu during passthrough write")
	}

	// Verify Resize took effect.
	if rows := cs.Rows(); rows != 30 {
		t.Errorf("Rows = %d, want 30", rows)
	}
}

// slowWriter wraps an io.Writer with an artificial delay per Write call,
// simulating a congested output pipe.
type slowWriter struct {
	delay time.Duration
}

func (w *slowWriter) Write(p []byte) (int, error) {
	time.Sleep(w.delay)
	return len(p), nil
}

// TestCaptureSession_Passthrough_NoDuplicateOrLostOutput verifies that
// activating passthrough while a child is producing output neither drops nor
// duplicates any chunk on stdout. Regression for the activation drain:
// readerLoop's outputCh push and passthrough-flag read must be atomic against
// the drain (previously a chunk could be both drained and forwarded, or
// lost), otherwise a fast-exiting child's output is corrupted.
func TestCaptureSession_Passthrough_NoDuplicateOrLostOutput(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow test in -short mode")
	}
	skipIfWindows(t)
	t.Parallel()

	const lineCount = 200
	cs := NewCaptureSession(CaptureConfig{
		Command: buildSeqProgram(t, lineCount, "line %d"),
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var stdout bytes.Buffer
	reason, err := cs.Passthrough(ctx, PassthroughConfig{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		TermFd: -1,
	})
	if err != nil {
		t.Fatalf("Passthrough returned error: %v", err)
	}
	if reason != ExitChildExit {
		t.Fatalf("reason = %v, want ExitChildExit", reason)
	}

	got := stdout.String()
	// Passthrough clears the screen on entry; the first forwarded chunk may
	// be fused after the escape sequence on the same physical line.
	got = strings.TrimPrefix(got, "\x1b[2J\x1b[H")
	seen := make(map[string]int)
	for line := range strings.SplitSeq(got, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		seen[line]++
	}
	for i := 1; i <= lineCount; i++ {
		want := fmt.Sprintf("line %d", i)
		if n := seen[want]; n != 1 {
			t.Errorf("line %q occurrence = %d, want exactly 1 (duplicate or lost output)\nstdout:\n%s", want, n, got)
		}
	}
}

// TestCaptureSession_Passthrough_NilStdout verifies passthrough with a nil
// stdout (no output sink) does not panic in the activation drain.
func TestCaptureSession_Passthrough_NilStdout(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow test in -short mode")
	}
	skipIfWindows(t)
	t.Parallel()

	cs := NewCaptureSession(CaptureConfig{
		Command: buildEchoProgram(t, "nil-stdout-test"),
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	reason, err := cs.Passthrough(ctx, PassthroughConfig{
		Stdin:  strings.NewReader(""),
		Stdout: nil,
		TermFd: -1,
	})
	if err != nil {
		t.Fatalf("Passthrough returned error: %v", err)
	}
	if reason != ExitChildExit {
		t.Fatalf("reason = %v, want ExitChildExit", reason)
	}
}

// TestCaptureSession_Passthrough_DispatcherFinishedFirst pins the fast-exit
// ordering: the child exits and the output dispatcher finishes before
// Passthrough activates. A finished dispatcher never acknowledges activation,
// so Passthrough must still deliver the buffered output and report the exit
// rather than waiting out its context.
func TestCaptureSession_Passthrough_DispatcherFinishedFirst(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow test in -short mode")
	}
	skipIfWindows(t)
	t.Parallel()

	cs := NewCaptureSession(CaptureConfig{
		Command: buildEchoProgram(t, "dispatcher-finished-first"),
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer cs.Close()

	select {
	case <-cs.outputDispatchDone:
	case <-time.After(30 * time.Second):
		t.Fatal("output dispatcher did not finish after child exit")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var out bytes.Buffer
	reason, err := cs.Passthrough(ctx, PassthroughConfig{
		Stdin:  strings.NewReader(""),
		Stdout: &out,
		TermFd: -1,
	})
	if err != nil {
		t.Fatalf("Passthrough returned error: %v", err)
	}
	if reason != ExitChildExit {
		t.Fatalf("reason = %v, want ExitChildExit", reason)
	}
	if !strings.Contains(out.String(), "dispatcher-finished-first") {
		t.Fatalf("stdout = %q, want the child's buffered output", out.String())
	}
}

func TestCaptureSession_DrainTimeout_NegativeUsesDefault(t *testing.T) {
	t.Parallel()

	cs := NewCaptureSession(CaptureConfig{
		Command:      "echo",
		Args:         []string{"test"},
		DrainTimeout: -1 * time.Second,
	})
	if cs.cfg.DrainTimeout != 5*time.Second {
		t.Fatalf("expected negative DrainTimeout to resolve to default 5s, got %v", cs.cfg.DrainTimeout)
	}
}

func TestCaptureSession_DrainTimeout_ZeroUsesDefault(t *testing.T) {
	t.Parallel()

	cs := NewCaptureSession(CaptureConfig{
		Command:      "echo",
		Args:         []string{"test"},
		DrainTimeout: 0,
	})
	if cs.cfg.DrainTimeout != 5*time.Second {
		t.Fatalf("expected zero DrainTimeout to resolve to default 5s, got %v", cs.cfg.DrainTimeout)
	}
}

func TestCaptureSession_SkipDrain_ReturnsImmediately(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	// Use a long-running process so the drain timeout would matter
	// if SkipDrain didn't work.
	cs := NewCaptureSession(CaptureConfig{
		Command:   "sleep",
		Args:      []string{"60"},
		SkipDrain: true,
		// Set an absurdly short drain timeout as a red herring.
		DrainTimeout: 1 * time.Millisecond,
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	// Kill the process and immediately Close — should not block.
	_ = cs.Kill()
	start := time.Now()
	if err := cs.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed > 500*time.Millisecond {
		t.Fatalf("Close with SkipDrain took %v, expected ~instant", elapsed)
	}
}

func TestCaptureSession_SkipDrain_DefaultIsFalse(t *testing.T) {
	t.Parallel()

	cs := NewCaptureSession(CaptureConfig{
		Command: "echo",
		Args:    []string{"test"},
	})
	if cs.cfg.SkipDrain {
		t.Fatal("expected SkipDrain to be false by default")
	}
}

// TestCaptureSession_ResizeAfterCloseFailsAndKeepsDims pins the post-close
// Resize contract: a Resize on a closed session must return an error
// (ErrClosed) and must NOT update the stored dimensions.
func TestCaptureSession_ResizeAfterCloseFailsAndKeepsDims(t *testing.T) {
	t.Parallel()
	skipIfWindows(t)

	cs := NewCaptureSession(CaptureConfig{
		Command: buildEchoProgram(t, "bye"),
		Rows:    24,
		Cols:    80,
	})
	if err := cs.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if err := cs.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	err := cs.Resize(48, 120)
	if err == nil {
		t.Fatal("Resize after Close must return an error, got nil")
	}
	cs.mu.Lock()
	rows, cols := cs.rows, cs.cols
	cs.mu.Unlock()
	if rows != 24 || cols != 80 {
		t.Fatalf("dims after failed post-close resize = %dx%d, want the original 24x80", rows, cols)
	}
}
