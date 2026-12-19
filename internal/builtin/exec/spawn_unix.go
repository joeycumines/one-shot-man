//go:build unix

package exec

import (
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"os/signal"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/joeycumines/one-shot-man/internal/termmux/pty/procexit"
)

// setProcAttr configures the command to create a new process group on Unix.
// This allows process-tree cancellation to terminate descendants via the
// negative process-group ID.
func setProcAttr(cmd *osexec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// shareProcessGroup keeps cmd in this process's group instead of leading its
// own. A terminal lets only its foreground group read it, so a child that
// inherits stdin from one must belong to the group the shell put there. Job
// control and terminal signals then reach both processes together.
func shareProcessGroup(cmd *osexec.Cmd, _ processTreeFactory) processTreeFactory {
	cmd.SysProcAttr = nil
	return func() (processTree, error) { return sharedProcessTree{}, nil }
}

// inForeground reports whether this process is in the foreground group of its
// controlling terminal, whatever its standard streams are.
func inForeground() bool {
	terminal, err := os.OpenFile("/dev/tty", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return false
	}
	defer terminal.Close()
	group, err := unix.IoctlGetInt(int(terminal.Fd()), unix.TIOCGPGRP)
	return err == nil && group == syscall.Getpgrp()
}

var sharedStartMu sync.Mutex

// startSharedProcess starts cmd with the default disposition for the job-control
// signals a terminal sends to background readers and writers. This process may
// ignore them (internal/termmux does), and an ignored signal stays ignored
// across exec: the child would then get EIO from the terminal instead of being
// stopped, and fail when resumed with fg. A caught signal is reset by exec, so
// catch them for the duration of the start.
func startSharedProcess(cmd *osexec.Cmd) error {
	sharedStartMu.Lock()
	defer sharedStartMu.Unlock()
	for _, sig := range []os.Signal{syscall.SIGTTIN, syscall.SIGTTOU} {
		if signal.Ignored(sig) {
			signal.Notify(make(chan os.Signal, 1), sig)
			defer signal.Ignore(sig)
		}
	}
	return cmd.Start()
}

// The tree owns the negative-PID signaling authority until close retires it.
// Every caller must close the tree before Cmd.Wait releases the leader's PID.
// This includes explicit signals and CommandContext's cancellation callback.
type unixProcessTree struct {
	mu       sync.Mutex
	closed   bool
	closeErr error
	send     func(int, syscall.Signal) error
}

func newProcessTree() (processTree, error) {
	return &unixProcessTree{send: syscall.Kill}, nil
}

func (*unixProcessTree) attach(*osexec.Cmd) error { return nil }

func (t *unixProcessTree) signal(cmd *osexec.Cmd, signal os.Signal) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return os.ErrProcessDone
	}
	sig, ok := signal.(syscall.Signal)
	if !ok {
		return fmt.Errorf("unsupported process group signal %v", signal)
	}
	return t.signalLocked(cmd, sig)
}

func (t *unixProcessTree) signalLocked(cmd *osexec.Cmd, sig syscall.Signal) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if cmd.Process.Pid <= 0 {
		return os.ErrInvalid
	}
	if err := t.send(-cmd.Process.Pid, sig); err != nil && err != syscall.ESRCH {
		if !(err == syscall.EPERM && procexit.ProcessGroupAbsentAfterExit(cmd.Process)) {
			return fmt.Errorf("signal process group: %w", err)
		}
	}
	return nil
}

func (t *unixProcessTree) kill(cmd *osexec.Cmd) error {
	return t.signal(cmd, syscall.SIGKILL)
}

func (t *unixProcessTree) close(cmd *osexec.Cmd) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed {
		// Retire even when the signal fails: after the caller reaps the
		// leader, this number can identify an unrelated process group.
		t.closed = true
		t.closeErr = t.signalLocked(cmd, syscall.SIGKILL)
	}
	return t.closeErr
}

// waitAndCloseProcessTree waits for cmd and closes its process tree. A child
// sharing this process's own group has no group to retire before the PID is
// released, so it is waited directly.
func waitAndCloseProcessTree(cmd *osexec.Cmd, tree processTree) (waitErr, closeErr error) {
	if _, ok := tree.(sharedProcessTree); ok {
		return cmd.Wait(), nil
	}
	return waitAndCloseProcessTreeWithProbe(cmd, tree, procexit.Observe)
}

func waitUnobservedProcessTree(cmd *osexec.Cmd, tree processTree, observeErr error) (waitErr, closeErr error) {
	// Without an exit observation, retaining negative-PID signaling across
	// Cmd.Wait would race PID reuse. Fail closed while ownership is certain,
	// retire all signal admission, and then reap. Retiring before a blocking
	// Wait without killing would prevent cancellation of a still-live child.
	if observeErr == nil {
		observeErr = errors.New("child exit was not observed before reap")
	}
	closeErr = tree.close(cmd)
	var directKillErr error
	if closeErr != nil {
		// Retiring group authority must not strand a still-live direct child.
		// os.Process.Kill uses its owned handle/signal guard; unlike a raw
		// negative PID, that authority is synchronized with Cmd.Wait.
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			directKillErr = fmt.Errorf("kill direct child after observation failure: %w", err)
		}
	}
	waitErr = cmd.Wait()
	// This group signal failed without an exit observation. Killing only the
	// direct child does not establish descendant containment; retain every
	// failure even if the group subsequently disappears.
	return waitErr, errors.Join(observeErr, closeErr, directKillErr)
}

func closeProcessTreeAfterReap(cmd *osexec.Cmd, _ processTree, closeErr error) error {
	if err := procexit.GroupAbsent(cmd.Process.Pid); err != nil {
		return errors.Join(closeErr, err)
	}
	// A zombie-only group can reject SIGKILL with EPERM on Darwin. Once a
	// read-only query proves the group absent, cleanup no longer requires a
	// retry. Other recorded cleanup failures retain their diagnostic.
	for cause := closeErr; cause != nil; cause = errors.Unwrap(cause) {
		if cause == syscall.EPERM {
			return nil
		}
	}
	if closeErr != nil && errors.Is(closeErr, syscall.EPERM) && procexit.IsCompletedProcessSignalError(closeErr) {
		return nil
	}
	return closeErr
}

// exitStatusUnclassified reports whether a recorded exit status cannot be
// presented to JS as one.
//
// A signalled child's ExitCode is -1, so a negative code on its own means
// nothing; only a negative code with no signal is genuinely unclassified, and
// that must reject rather than masquerade as the command's own status.
func exitStatusUnclassified(code int, waitErr error) bool {
	return code < 0 && processExitSignal(waitErr) == ""
}

func processExitSignal(err error) string {
	var exitErr *osexec.ExitError
	if !errors.As(err, &exitErr) {
		return ""
	}
	if exitErr.ProcessState == nil {
		// Defensive: a synthesized ExitError has no process state to read a
		// signal from. No signal is reported for it, and callers treat the
		// child as having no signal.
		return ""
	}
	return processStateSignal(exitErr.ProcessState)
}

// processStateSignal names the signal that terminated a reaped child, or ""
// when it exited normally. Reading it at reap time keeps the name available
// even when cmd.Wait returned a context error whose chain hides the ExitError.
func processStateSignal(ps *os.ProcessState) string {
	if ps == nil {
		return ""
	}
	status, ok := ps.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return ""
	}
	switch signal := status.Signal(); signal {
	case syscall.SIGHUP:
		return "SIGHUP"
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGQUIT:
		return "SIGQUIT"
	case syscall.SIGKILL:
		return "SIGKILL"
	case syscall.SIGTERM:
		return "SIGTERM"
	case syscall.SIGUSR1:
		return "SIGUSR1"
	case syscall.SIGUSR2:
		return "SIGUSR2"
	default:
		return fmt.Sprintf("signal %d", signal)
	}
}

// signalFromName resolves a signal name to an os.Signal, accepting the
// "SIG"-prefixed and bare forms. POSIX-only constants live in this
// unix-tagged file so the package still builds on Windows and Plan 9.
func signalFromName(name string) os.Signal {
	if sig, ok := map[string]os.Signal{
		"SIGHUP": syscall.SIGHUP, "SIGINT": syscall.SIGINT, "SIGQUIT": syscall.SIGQUIT,
		"SIGTERM": syscall.SIGTERM, "SIGUSR1": syscall.SIGUSR1, "SIGUSR2": syscall.SIGUSR2,
	}[name]; ok {
		return sig
	}
	if sig, ok := map[string]os.Signal{
		"HUP": syscall.SIGHUP, "INT": syscall.SIGINT, "QUIT": syscall.SIGQUIT,
		"TERM": syscall.SIGTERM, "USR1": syscall.SIGUSR1, "USR2": syscall.SIGUSR2,
	}[name]; ok {
		return sig
	}
	return nil
}
