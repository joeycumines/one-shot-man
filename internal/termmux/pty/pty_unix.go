//go:build !windows

package pty

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	creackpty "github.com/creack/pty"
	"github.com/joeycumines/one-shot-man/internal/termmux/pty/procexit"
	"golang.org/x/sys/unix"
)

// unixProcessHandle owns the child until the custom wait4 reaper finishes.
// Reaping and signaling share mu: once wait4 releases the PID, no signal may
// target the old process group, even before Process.done has been published.
type unixProcessHandle struct {
	waitMu       sync.Mutex
	mu           sync.Mutex
	process      *os.Process
	pid          int
	waitFinished bool
	waitErr      error
	cleanupErr   error
}

type unixExitError struct {
	status unix.WaitStatus
}

func (e *unixExitError) Error() string {
	return "pty: process exited unsuccessfully"
}

func (e *unixExitError) ExitCode() int {
	if e.status.Exited() {
		return e.status.ExitStatus()
	}
	if e.status.Signaled() {
		return 128 + int(e.status.Signal())
	}
	return -1
}

func (h *unixProcessHandle) wait(release func(), observe func(*os.Process) (bool, error), kill func(int, syscall.Signal) error) (waitErr, cleanupErr error) {
	// Only one waiter may consume the status. Observe must run without mu so
	// cancellation can still signal a live child while the observer blocks.
	h.waitMu.Lock()
	defer h.waitMu.Unlock()
	h.mu.Lock()
	if h.waitFinished {
		waitErr, cleanupErr = h.waitErr, h.cleanupErr
		h.mu.Unlock()
		if release != nil {
			release()
		}
		return
	}
	h.mu.Unlock()
	observed, observeErr := observe(h.process)
	if !observed && observeErr == nil {
		observeErr = errors.New("pty: child exit was not observed before reap")
	}
	// Releasing the retained slave also lets a Darwin child finish exiting.
	// The child's PID remains reserved until the Wait4 below consumes it.
	if release != nil {
		release()
	}
	var groupSignalErr, directKillErr error
	// Successful observation preserves the direct child's own exit status.
	// If observation failed, fail closed while the original unreaped child
	// still reserves the group identity, and retain the observation failure.
	h.mu.Lock()
	if err := kill(-h.pid, syscall.SIGKILL); err != syscall.ESRCH {
		groupSignalErr = err
	}
	if !observed && groupSignalErr != nil {
		// Our custom wait4 bypasses os.Process's wait/signal guard, so this
		// direct-child fallback must stay under mu before any consuming wait.
		// It cannot establish descendant cleanup; keep the group failure.
		if err := h.process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			directKillErr = fmt.Errorf("pty: kill direct child after observation failure: %w", err)
		}
	}
	h.mu.Unlock()
	for {
		h.mu.Lock()
		var status unix.WaitStatus
		var usage unix.Rusage
		waited, err := unix.Wait4(h.pid, &status, unix.WNOHANG, &usage)
		if errors.Is(err, unix.EINTR) {
			h.mu.Unlock()
			continue
		}
		if err == nil && waited == 0 {
			h.mu.Unlock()
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if err == nil && (!status.Exited() || status.ExitStatus() != 0) {
			err = &unixExitError{status: status}
		}
		// An unsuccessful wait also ends ownership: an ECHILD result, for
		// example, cannot authorize signaling a possibly recycled PID.
		h.waitFinished = true
		h.waitErr = err
		h.mu.Unlock()
		waitErr = err
		cleanupErr = errors.Join(observeErr, directKillErr)
		if groupSignalErr != nil {
			// There is no authority to signal this group after reap. Only a
			// read-only absence check can resolve a zombie-only EPERM without
			// risking a reused process-group ID. Observation failures survive.
			absentErr := procexit.GroupAbsent(h.pid)
			if absentErr == nil {
				if observed && groupSignalErr == syscall.EPERM {
					// A zombie-only Darwin group can reject the signal.
					// Only this syscall outcome is superseded by absence;
					// an independent observation-handle error survives.
					groupSignalErr = nil
				}
			}
			if groupSignalErr != nil {
				groupSignalErr = fmt.Errorf("pty: terminate process group before reap: %w", groupSignalErr)
			}
			cleanupErr = errors.Join(cleanupErr, groupSignalErr, absentErr)
		}
		h.mu.Lock()
		h.cleanupErr = cleanupErr
		h.mu.Unlock()
		return
	}
}

func (h *unixProcessHandle) Wait() error {
	waitErr, cleanupErr := h.wait(nil, procexit.Observe, syscall.Kill)
	return errors.Join(waitErr, cleanupErr)
}

func (h *unixProcessHandle) Signal(sig os.Signal) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.waitFinished {
		return os.ErrProcessDone
	}
	if h.process == nil {
		return errors.New("pty: process not started")
	}
	// Signal the process group created when the child starts its own session.
	// Use negative PID to target the group. If type assertion fails,
	// fall back to signaling the individual PID.
	if sysSig, ok := sig.(syscall.Signal); ok {
		err := syscall.Kill(-h.pid, sysSig)
		if errors.Is(err, syscall.EPERM) && procexit.ProcessGroupAbsentAfterExit(h.process) {
			// Darwin can reject a group signal while the exited leader is
			// still unreaped. mu prevents a wait4 from releasing that identity
			// between the failed signal and this read-only confirmation.
			return nil
		}
		return err
	}
	// Fallback for non-syscall.Signal types (e.g., custom signals).
	return h.process.Signal(sig)
}

func (h *unixProcessHandle) Pid() int {
	return h.pid
}

func isCompletedProcessSignalError(err error) bool {
	return errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH)
}

// Spawn allocates a PTY and starts the given command.
// The returned Process must be closed to prevent resource leaks.
//
// On macOS, a PTY slave fd reference is kept alive in the parent process
// until Close() is called. This prevents the kernel from delivering EIO
// on the master side before buffered data is drained — a known macOS
// behavior when the last slave fd closes (e.g., fast-exiting commands
// like echo or pwd).
func Spawn(ctx context.Context, cfg SpawnConfig) (*Process, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.Command == "" {
		return nil, errors.New("pty: command is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg.applyDefaults()

	// When Command contains spaces and Args is empty, split Command
	// into binary + args using POSIX shell word-splitting rules.
	// This allows callers to pass "ollama launch my-agent --config" as
	// a single Command string without pre-splitting.
	binary, args := cfg.Command, cfg.Args
	if len(cfg.Args) == 0 {
		var err error
		binary, args, err = splitCommand(cfg.Command)
		if err != nil {
			return nil, err
		}
	}

	// Create PTY pair manually so we can keep the slave fd alive.
	// creack/pty.StartWithSize always closes the slave in the parent,
	// which causes data loss on macOS for fast-exiting processes.
	ptmx, tty, err := creackpty.Open()
	if err != nil {
		return nil, fmt.Errorf("pty: failed to open pty: %w", err)
	}

	// Sanitize the initial termios on the slave:
	//   TOSTOP — background process group members may write to the terminal
	//     (and call tcsetattr) without receiving SIGTTOU; without this,
	//     children that run in their own process group (Setpgid: true below)
	//     are stopped by the kernel as soon as they touch the terminal.
	//   ECHO / ECHOCTL / ECHONL — the line discipline must not echo input
	//     before the child configures its own terminal. The osm launcher
	//     writes OSC 10/11 color replies into the child PTY as soon as the
	//     outer terminal answers, which can precede the child entering raw
	//     mode; with kernel echo enabled those bytes are reflected as visible
	//     caret notation ("^[]10;rgb:...^G") — the mangled startup output.
	//     A child that wants canonical echo enables it itself.
	sanitizeInitialTermios(int(tty.Fd()))

	// Set initial window size.
	if err := creackpty.Setsize(ptmx, &creackpty.Winsize{
		Rows: cfg.Rows,
		Cols: cfg.Cols,
	}); err != nil {
		ptmx.Close()
		tty.Close()
		return nil, fmt.Errorf("pty: failed to set size: %w", err)
	}

	// This package reaps with wait4 rather than Cmd.Wait. CommandContext's
	// cancellation goroutine requires Cmd.Wait to release it, so it could
	// otherwise outlive the child and signal a recycled process-group ID.
	// A separately owned context hook below is stopped before publishing done.
	cmd := exec.Command(binary, args...)

	// Set working directory.
	if cfg.Dir != "" {
		cmd.Dir = cfg.Dir
	}

	// Build environment: inherit parent env and replace configured keys,
	// unless EnvReplace asks for exactly the configured keys plus TERM.
	env := os.Environ()
	if cfg.EnvReplace {
		env = nil
	}
	overrides := make(map[string]string, len(cfg.Env)+1)
	overrides["TERM"] = cfg.Term
	maps.Copy(overrides, cfg.Env)
	for i, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if value, exists := overrides[key]; exists {
			env[i] = key + "=" + value
			delete(overrides, key)
		}
	}
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}
	cmd.Env = env

	// Wire the slave PTY as the process's stdio.
	cmd.Stdin = tty
	cmd.Stdout = tty
	cmd.Stderr = tty

	// Run the child in a new session and make the slave PTY its controlling
	// terminal. This places the child in the foreground process group of its
	// own terminal without relying on the parent to call tcsetpgrp, which may
	// fail when the parent is not the session leader (e.g. under termtest).
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := ctx.Err(); err != nil {
		return nil, errors.Join(err, ptmx.Close(), tty.Close())
	}
	if err := cmd.Start(); err != nil {
		ptmx.Close()
		tty.Close()
		return nil, fmt.Errorf("pty: failed to start command %q: %w", cfg.Command, err)
	}

	handle := &unixProcessHandle{process: cmd.Process, pid: cmd.Process.Pid}
	done := make(chan struct{})

	proc := &Process{
		ptyFile:           ptmx,
		ttyFile:           tty, // keep slave alive until Close()
		done:              done,
		cmd:               handle,
		exitCode:          -1,
		writeTimeout:      cfg.WriteTimeout,
		closeGracefulWait: cfg.CloseGracePeriod,
		closeForceWait:    cfg.CloseForceWait,
	}
	cancelDone := make(chan struct{})
	stopCancel := context.AfterFunc(ctx, func() {
		defer close(cancelDone)
		if err := handle.Signal(syscall.SIGKILL); err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) && !(errors.Is(err, syscall.EPERM) && procexit.IsCompletedProcessSignalError(err)) {
			proc.mu.Lock()
			proc.exitErr = errors.Join(proc.exitErr, fmt.Errorf("pty: cancel process group: %w", err))
			proc.mu.Unlock()
		}
	})

	// Poll for child termination without waiting on the retained slave. Once
	// the kernel reports exit, release the duplicate so the PTY reader can
	// drain buffered bytes and terminate; wait4 also provides final status.
	go func() {
		defer proc.finishWait()
		waitErr, cleanupErr := handle.wait(func() {
			proc.mu.Lock()
			ttyToClose := proc.ttyFile
			proc.ttyFile = nil
			proc.mu.Unlock()
			if ttyToClose != nil {
				if err := ttyToClose.Close(); err != nil {
					proc.mu.Lock()
					proc.exitErr = errors.Join(proc.exitErr, fmt.Errorf("pty: close retained slave: %w", err))
					proc.mu.Unlock()
				}
			}
		}, procexit.Observe, syscall.Kill)
		if !stopCancel() {
			// A running cancellation callback may still be publishing its
			// signal error. Join it before the final result becomes observable.
			<-cancelDone
		}
		// wait4 does not release os.Process's platform handle (such as a
		// Linux pidfd). The terminal guard prevents further use of it.
		releaseErr := cmd.Process.Release()

		proc.mu.Lock()
		defer proc.mu.Unlock()
		proc.exitErr = errors.Join(proc.exitErr, cleanupErr)
		if releaseErr != nil {
			proc.exitErr = errors.Join(proc.exitErr, fmt.Errorf("pty: release process handle: %w", releaseErr))
		}
		if exitErr, ok := errors.AsType[*unixExitError](waitErr); ok {
			proc.exitCode = exitErr.ExitCode()
			// A non-zero exit status is not an operational error; callers
			// (e.g. CaptureSession.Wait) expect the exit code with a nil
			// error so they can distinguish expected non-zero exits from
			// genuine wait failures.
			return
		}
		if waitErr != nil {
			proc.exitCode = -1
			proc.exitErr = errors.Join(proc.exitErr, waitErr)
			return
		}
		proc.exitCode = 0
	}()

	return proc, nil
}

// platformResize implements PTY resize on Unix using TIOCSWINSZ ioctl.
// Must be called with p.mu held.
func (p *Process) platformResize(rows, cols uint16) error {
	return creackpty.Setsize(p.ptyFile, &creackpty.Winsize{
		Rows: rows,
		Cols: cols,
	})
}

// platformClose is a no-op on Unix — all cleanup is handled by Close().
func (p *Process) platformClose() error { return nil }

// platformClosePseudoConsole is a no-op on Unix (no ConPTY).
func (p *Process) platformClosePseudoConsole() {}

// sanitizeInitialTermios clears the line-discipline flags a spawned TUI
// child must not inherit: TOSTOP (background writers get SIGTTOU), ECHO and
// ECHONL (kernel echo of input, which reflects launcher-written control
// sequences as visible caret notation until the child sets raw mode), and
// ECHOCTL (the flag that renders those control characters as ^X notation).
func sanitizeInitialTermios(fd int) {
	termios, err := unix.IoctlGetTermios(fd, tcgets)
	if err != nil {
		return
	}
	// Typed via the platform's own Lflag width (uint64 darwin/BSD, uint32
	// linux); the flag constants are untyped so this compiles on both.
	var cleared unix.Termios
	cleared.Lflag = unix.TOSTOP | unix.ECHO | unix.ECHOCTL | unix.ECHONL
	if termios.Lflag&cleared.Lflag == 0 {
		return // already clear
	}
	termios.Lflag &^= cleared.Lflag
	_ = unix.IoctlSetTermios(fd, tcsets, termios)
}
