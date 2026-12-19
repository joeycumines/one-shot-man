//go:build windows

package exec

import (
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/joeycumines/one-shot-man/internal/termmux/pty/procexit"
)

// setProcAttr starts the child suspended so it can be assigned to a Job Object
// before its first user instruction runs. Closing the job on every exit path
// makes the process-tree lifetime explicit and prevents descendants from
// escaping containment during the attach/resume window.
//
// For cmd.exe it also supplies a raw command line. Go's default Windows
// quoting targets CommandLineToArgvW, but cmd.exe parses its command line with
// its own rules: escaping a compound command such as
// `cd /d "dir" && "exe" args` through CommandLineToArgvW rules corrupts the
// quoting, and cmd.exe fails with "The filename, directory name, or volume
// label syntax is incorrect." Passing the full command line verbatim (program
// name, then the caller's arguments joined by spaces, per cmd.exe's own
// convention) preserves the intended quoting.
//
// SysProcAttr.CmdLine replaces the whole line CreateProcess hands the child, so
// it must still begin with the program-name token. Only that token is escaped
// (it may be a path with spaces); everything after it is parsed by cmd.exe
// itself, so it is joined unmodified.
func setProcAttr(cmd *osexec.Cmd) {
	attr := &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	if isCmdExe(cmd.Path) && len(cmd.Args) > 1 {
		attr.CmdLine = syscall.EscapeArg(cmd.Args[0]) + " " + strings.Join(cmd.Args[1:], " ")
	}
	cmd.SysProcAttr = attr
}

// inForeground is always true on Windows: an interrupt exists only as a console
// event, and the console sends it to every process attached to it.
func inForeground() bool { return true }

// shareProcessGroup changes nothing on Windows: console input and Ctrl-C reach
// every process attached to the console, and a Job Object does not affect that.
func shareProcessGroup(_ *osexec.Cmd, newTree processTreeFactory) processTreeFactory {
	return newTree
}

func startSharedProcess(cmd *osexec.Cmd) error { return cmd.Start() }

// isCmdExe reports whether path names cmd.exe (case-insensitively, with or
// without its extension), matching how Windows resolves the program name.
func isCmdExe(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	return base == "cmd" || base == "cmd.exe"
}

func closeProcessTreeAfterReap(cmd *osexec.Cmd, tree processTree, closeErr error) error {
	if closeErr != nil {
		return closeErr
	}
	// The Job Object remains owned independently of the direct child's PID.
	return tree.close(cmd)
}

func waitAndCloseProcessTree(cmd *osexec.Cmd, tree processTree) (waitErr, closeErr error) {
	return waitAndCloseProcessTreeWithProbe(cmd, tree, procexit.Observe)
}

func waitUnobservedProcessTree(cmd *osexec.Cmd, tree processTree, observeErr error) (waitErr, closeErr error) {
	waitErr = cmd.Wait()
	closeErr = errors.Join(observeErr, tree.close(cmd))
	return
}

type windowsProcessTree struct {
	mu         sync.Mutex
	job        windows.Handle
	ready      chan struct{}
	finished   bool
	attachErr  error
	closed     bool
	terminated bool
}

func newProcessTree() (processTree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("create process job: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		closeErr := windows.CloseHandle(job)
		return nil, errors.Join(fmt.Errorf("configure process job: %w", err), closeErr)
	}
	return &windowsProcessTree{
		job:   job,
		ready: make(chan struct{}),
	}, nil
}

func (t *windowsProcessTree) finish(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished {
		return
	}
	t.attachErr = err
	t.finished = true
	close(t.ready)
}

func (t *windowsProcessTree) failAttach(err error) error {
	if err == nil {
		err = os.ErrInvalid
	}
	t.finish(err)
	t.mu.Lock()
	job := t.job
	t.job = 0
	t.closed = true
	t.mu.Unlock()
	if job != 0 {
		if closeErr := windows.CloseHandle(job); closeErr != nil {
			return errors.Join(err, &processTreeCloseError{err: fmt.Errorf("close process job after attach failure: %w", closeErr)})
		}
	}
	return err
}

func (t *windowsProcessTree) attach(cmd *osexec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return t.failAttach(os.ErrInvalid)
	}

	t.mu.Lock()
	job := t.job
	closed := t.closed
	t.mu.Unlock()
	if closed || job == 0 {
		return t.failAttach(os.ErrProcessDone)
	}

	var assignErr error
	if err := cmd.Process.WithHandle(func(handle uintptr) {
		assignErr = windows.AssignProcessToJobObject(job, windows.Handle(handle))
	}); err != nil {
		return t.failAttach(fmt.Errorf("open child process handle: %w", err))
	}
	if assignErr != nil {
		return t.failAttach(fmt.Errorf("assign child process to job: %w", assignErr))
	}
	if err := resumeProcess(cmd.Process.Pid); err != nil {
		return t.failAttach(fmt.Errorf("resume child process: %w", err))
	}

	t.finish(nil)
	return nil
}

func resumeProcess(pid int) (err error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("snapshot process threads: %w", err)
	}
	defer func() {
		if closeErr := windows.CloseHandle(snapshot); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close process thread snapshot: %w", closeErr))
		}
	}()

	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	if err := windows.Thread32First(snapshot, &entry); err != nil {
		return fmt.Errorf("enumerate process threads: %w", err)
	}
	for {
		if entry.OwnerProcessID == uint32(pid) {
			thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
			if err != nil {
				return fmt.Errorf("open primary process thread: %w", err)
			}
			_, resumeErr := windows.ResumeThread(thread)
			closeErr := windows.CloseHandle(thread)
			if resumeErr != nil {
				return fmt.Errorf("resume primary process thread: %w", resumeErr)
			}
			if closeErr != nil {
				return fmt.Errorf("close primary process thread handle: %w", closeErr)
			}
			return nil
		}
		if err := windows.Thread32Next(snapshot, &entry); err != nil {
			return fmt.Errorf("find primary process thread: %w", err)
		}
	}
}

func (t *windowsProcessTree) kill(_ *osexec.Cmd) error {
	t.mu.Lock()
	ready := t.ready
	t.mu.Unlock()
	<-ready

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.attachErr != nil {
		return t.attachErr
	}
	if t.closed || t.job == 0 {
		return nil
	}
	if t.terminated {
		return nil
	}
	if err := windows.TerminateJobObject(t.job, 1); err != nil {
		return fmt.Errorf("terminate process job: %w", err)
	}
	t.terminated = true
	return nil
}

func (t *windowsProcessTree) close(_ *osexec.Cmd) error {
	// A start failure has no attach phase to signal readiness. Close the gate
	// so CommandContext's cancellation watcher cannot wait forever.
	select {
	case <-t.ready:
	default:
		t.finish(nil)
	}

	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	job := t.job
	t.job = 0
	t.closed = true
	t.mu.Unlock()
	if job == 0 {
		return nil
	}
	return windows.CloseHandle(job)
}

// exitStatusUnclassified reports whether a recorded exit status cannot be
// presented to JS as one.
//
// Never on Windows: a process exit code is a DWORD, and the reaper stores it as
// `int(uint32)`, so every status the OS reports reads back non-negative on
// 64-bit targets and — importantly — an NTSTATUS such as
// 0xC0000142 (STATUS_DLL_INIT_FAILED) reads back NEGATIVE on 32-bit targets
// (release.yml builds windows/386). Treating that negative value as an
// unclassified failure would reject a perfectly ordinary ConPTY exit, so the
// signed-code heuristic that Unix needs (where a signal makes the code -1) must
// not be applied here.
func exitStatusUnclassified(int, error) bool {
	return false
}

func processExitSignal(error) string {
	return ""
}

// processStateSignal is always empty on Windows: the platform reports an exit
// code, never a POSIX signal, and the signed-code heuristic that Unix needs
// does not apply (see exitStatusUnclassified above).
func processStateSignal(*os.ProcessState) string {
	return ""
}

// signalFromName resolves the POSIX-style signal names the JS surface
// accepts. Windows has no POSIX signal delivery: every known name maps to
// os.Interrupt as a dummy accepted os.Signal, and signalProcess provides the
// only (terminate-style) delivery anyway. Unknown names still return nil so a
// typo'd signal rejects with os.ErrInvalid instead of degrading into a kill.
func signalFromName(name string) os.Signal {
	switch name {
	case "SIGHUP", "HUP", "SIGINT", "INT", "SIGQUIT", "QUIT", "SIGTERM", "TERM",
		"SIGUSR1", "USR1", "SIGUSR2", "USR2":
		return os.Interrupt
	default:
		return nil
	}
}

// signal is a Windows approximation: the platform tree owner provides
// terminate-style delivery for the entire process tree.
func (t *windowsProcessTree) signal(cmd *osexec.Cmd, _ os.Signal) error {
	return t.kill(cmd)
}
