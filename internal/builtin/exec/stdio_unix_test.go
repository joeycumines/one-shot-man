//go:build unix

package exec

import (
	"bufio"
	"context"
	"io"
	"os"
	osexec "os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

// TestSpawnChild_InheritedTerminalIsReadable fails if the child leads its own
// process group: a background group cannot read its controlling terminal.
func TestSpawnChild_InheritedTerminalIsReadable(t *testing.T) {
	skipSlow(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := osexec.CommandContext(ctx, os.Args[0])
	cmd.Env = append(os.Environ(), stdioHelperEnv+"=parent-tty", "GORACE=atexit_sleep_ms=0")
	terminal, err := pty.Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	if _, err := io.WriteString(terminal, "typed\n"); err != nil {
		t.Fatal(err)
	}
	// Linux reports EIO rather than EOF once the last terminal holder exits.
	output, _ := io.ReadAll(terminal)
	_ = cmd.Wait()
	if want := `tty=true,true,true read="typed\n" err=<nil>`; !strings.Contains(string(output), want) {
		t.Errorf("terminal output = %q, want it to contain %q", output, want)
	}
	if code := cmd.ProcessState.ExitCode(); code != 7 {
		t.Errorf("exit code = %d, want 7", code)
	}
}

// TestSpawnChild_TerminalQuitIsTheChilds presses Ctrl-\ on a terminal shared by
// this process and its child. Without the foreground handling the Go runtime
// dumps every goroutine and exits 2 before the child's status is known.
func TestSpawnChild_TerminalQuitIsTheChilds(t *testing.T) {
	skipSlow(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := osexec.CommandContext(ctx, os.Args[0])
	cmd.Env = append(os.Environ(), stdioHelperEnv+"=parent-quit", "GORACE=atexit_sleep_ms=0")
	terminal, err := pty.Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	reader := bufio.NewReader(terminal)
	if line, err := reader.ReadString('\n'); err != nil || !strings.Contains(line, "ready") {
		t.Fatalf("first line = (%q, %v), want ready", line, err)
	}
	if _, err := terminal.Write([]byte{0x1c}); err != nil {
		t.Fatal(err)
	}
	output, _ := io.ReadAll(reader)
	_ = cmd.Wait()
	if want := "foreground=true running=true after=false signal=SIGQUIT"; !strings.Contains(string(output), want) {
		t.Errorf("terminal output = %q, want it to contain %q", output, want)
	}
	if code := cmd.ProcessState.ExitCode(); code != 7 {
		t.Errorf("exit code = %d, want 7", code)
	}
}

// TestInForeground_WithoutATerminal runs in a new session, which has no
// controlling terminal even when the tests were started from one.
func TestInForeground_WithoutATerminal(t *testing.T) {
	skipSlow(t)
	cmd := osexec.CommandContext(t.Context(), os.Args[0])
	cmd.Env = append(os.Environ(), stdioHelperEnv+"=foreground", "GORACE=atexit_sleep_ms=0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	output, err := cmd.Output()
	if err != nil || string(output) != "foreground=false\n" {
		t.Errorf("output = (%q, %v), want foreground=false", output, err)
	}
}

// TestInForeground_BackgroundJob has a controlling terminal, unlike the test
// above, but runs as a background job of the shell that leads its session.
func TestInForeground_BackgroundJob(t *testing.T) {
	skipSlow(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := osexec.CommandContext(ctx, "sh", "-c", `set -m; "$0" & wait`, os.Args[0])
	cmd.Env = append(os.Environ(), stdioHelperEnv+"=foreground", "GORACE=atexit_sleep_ms=0")
	terminal, err := pty.Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	output, _ := io.ReadAll(terminal)
	_ = cmd.Wait()
	if !strings.Contains(string(output), "foreground=false") {
		t.Errorf("terminal output = %q, want foreground=false", output)
	}
}

// TestSpawnChild_SharedGroupSignalsOnlyTheChild would kill the test process
// itself if a signal were delivered to the shared group.
func TestSpawnChild_SharedGroupSignalsOnlyTheChild(t *testing.T) {
	skipSlow(t)
	t.Parallel()
	for name, stop := range map[string]func(*ChildProcess) error{
		"SIGTERM": func(c *ChildProcess) error { return c.Signal("SIGTERM") },
		"SIGKILL": (*ChildProcess).Kill,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			child, err := SpawnChild(ctx, SpawnConfig{
				Command: "sleep",
				Args:    []string{"30"},
				Stdio:   [3]StdioMode{StdioInherit, StdioIgnore, StdioIgnore},
			})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := syscall.Getpgid(child.Pid()); err != nil || got != syscall.Getpgrp() {
				t.Errorf("child process group = (%d, %v), want the shared group %d", got, err, syscall.Getpgrp())
			}
			if err := stop(child); err != nil {
				t.Fatal(err)
			}
			if _, err := child.WaitContext(ctx); ctx.Err() != nil {
				t.Fatalf("child outlived %s: %v", name, err)
			}
			if got := child.recordedSignalAtSettlement(); got != name {
				t.Errorf("recorded signal = %q, want %q", got, name)
			}
			if err := child.Signal("SIGTERM"); err != nil {
				t.Errorf("signal after exit = %v, want a no-op", err)
			}
		})
	}
}

// TestSpawnChild_InheritedStdinRestoresJobControlSignals is not parallel: it
// changes this process's signal dispositions. POSIX forbids a shell from
// trapping a signal that was ignored when it started, so the trap runs only if
// the child got the default disposition.
func TestSpawnChild_InheritedStdinRestoresJobControlSignals(t *testing.T) {
	skipSlow(t)
	signal.Ignore(syscall.SIGTTIN, syscall.SIGTTOU)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	child, err := SpawnChild(ctx, SpawnConfig{
		Command: "sh",
		Args:    []string{"-c", `trap 'echo in' TTIN; trap 'echo out' TTOU; kill -TTIN $$; kill -TTOU $$; :`},
		Stdio:   [3]StdioMode{StdioInherit, StdioPipe, StdioIgnore},
	})
	if err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	for {
		data, done, err := child.ReadStdoutContext(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if done {
			break
		}
		output.WriteString(data)
	}
	if output.String() != "in\nout\n" {
		t.Errorf("trapped signals = %q, want both", output.String())
	}
	if !signal.Ignored(syscall.SIGTTIN) || !signal.Ignored(syscall.SIGTTOU) {
		t.Error("the parent's ignored dispositions were not restored")
	}
}
