//go:build windows

package pty

import (
	"context"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var conPTYKernel32 = windows.NewLazySystemDLL("kernel32.dll")

// windowsProcessHandle wraps a Windows process handle created via
// CreateProcess with a ConPTY pseudoconsole attached.
type windowsProcessHandle struct {
	process   windows.Handle
	thread    windows.Handle // retained only when the initial CloseHandle failed
	pid       uint32
	conPTY    windows.Handle // pseudoconsole handle; zero when closed
	inputRead windows.Handle // PTY-side input read handle; kept open for ConPTY's reader thread
	mu        sync.Mutex     // guards conPTY against concurrent close/Signal
	tree      *ownedProcessTree
}

// closeConPTY closes the pseudoconsole handle if not already closed.
// Thread-safe — callers do NOT need to hold any external lock.
// It intentionally leaves inputRead open: the ConPTY input pipe must remain
// alive until the child has terminated, otherwise a pre-Wait
// ClosePseudoConsole severs the pipe and the child fails to initialize
// (STATUS_DLL_INIT_FAILED 0xC0000142, observed as exit 3221225794 in
// TestProcess_ClosePseudoConsole_ConPTY). inputRead is closed only during
// explicit console teardown (see platformClose).
func (h *windowsProcessHandle) closeConPTY() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conPTY != 0 {
		windows.ClosePseudoConsole(h.conPTY)
		h.conPTY = 0
	}
}

// closeInputRead closes the ConPTY input read handle kept for the ConPTY's
// reader thread. It is separated from closeConPTY so that
// platformClosePseudoConsole can flush the ConPTY output pipe (via
// ClosePseudoConsole) without severing the input pipe while the child is
// still running. Only platformClose, after closing the pseudoconsole, should
// close inputRead to avoid premature STATUS_DLL_INIT_FAILED.
func (h *windowsProcessHandle) closeInputRead() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.inputRead != 0 {
		err := windows.CloseHandle(h.inputRead)
		h.inputRead = 0
		if err != nil {
			return fmt.Errorf("pty: close console input handle: %w", err)
		}
	}
	return nil
}

func (h *windowsProcessHandle) Wait() error {
	event, err := windows.WaitForSingleObject(h.process, windows.INFINITE)
	if err != nil {
		return fmt.Errorf("pty: WaitForSingleObject: %w", err)
	}
	if event != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("pty: WaitForSingleObject: unexpected event %d", event)
	}
	return nil
}

func (h *windowsProcessHandle) Signal(sig os.Signal) error {
	switch sig {
	case syscall.SIGTERM:
		// Graceful shutdown: close the pseudoconsole, which signals
		// a console-close event to the child process. If the ConPTY
		// was already closed (e.g. by the process-exit watcher),
		// escalate to terminate.
		h.mu.Lock()
		alreadyClosed := h.conPTY == 0
		h.mu.Unlock()
		h.closeConPTY()
		if alreadyClosed {
			return h.terminate()
		}
		return nil
	default:
		// SIGKILL, SIGINT, SIGHUP, etc. — force terminate.
		return h.terminate()
	}
}

func (h *windowsProcessHandle) terminate() error {
	// Console closure can block while ConPTY flushes output. Its mutex must
	// never prevent cancellation from terminating the job during that wait.
	return h.tree.kill()
}

func (h *windowsProcessHandle) Pid() int {
	return int(h.pid)
}

func isCompletedProcessSignalError(err error) bool {
	// A released job has already recorded its teardown result. Access denied
	// from TerminateJobObject is an actual failure, unlike the documented
	// already-exited-process result of TerminateProcess.
	return errors.Is(err, os.ErrProcessDone)
}

func closeWindowsHandle(name string, handle windows.Handle) error {
	if handle != 0 {
		if err := windows.CloseHandle(handle); err != nil {
			return fmt.Errorf("pty: close %s handle: %w", name, err)
		}
	}
	return nil
}

// windowsJobAccounting matches JOBOBJECT_BASIC_ACCOUNTING_INFORMATION. The
// four LARGE_INTEGER values are followed by four DWORD values on both Windows
// architectures; in particular ActiveProcesses is a 32-bit count, not a PID.
type windowsJobAccounting struct {
	totalUserTime            int64
	totalKernelTime          int64
	periodUserTime           int64
	periodKernelTime         int64
	totalPageFaultCount      uint32
	totalProcesses           uint32
	activeProcesses          uint32
	totalTerminatedProcesses uint32
}

func newWindowsProcessTree() (windows.Handle, *ownedProcessTree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("pty: create job: %w", err)
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return 0, nil, errors.Join(fmt.Errorf("pty: configure job: %w", err), closeWindowsHandle("job", job))
	}
	tree := &ownedProcessTree{
		terminate: func() error { return windows.TerminateJobObject(job, 1) },
		empty: func() (bool, error) {
			var accounting windowsJobAccounting
			err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation,
				uintptr(unsafe.Pointer(&accounting)), uint32(unsafe.Sizeof(accounting)), nil)
			return accounting.activeProcesses == 0, err
		},
		release: func() error { return windows.CloseHandle(job) },
	}
	return job, tree, nil
}

// rollbackSuspendedProcess owns a primary thread that has not run user code.
// It still reports every teardown failure, but a failed rollback cannot have
// spawned descendants or accessed files in the requested working directory.
func rollbackSuspendedProcess(pi windows.ProcessInformation, job windows.Handle, budget time.Duration) error {
	killErr := windows.TerminateProcess(pi.Process, 1)
	var milliseconds uint64
	if budget > 0 {
		milliseconds = uint64(budget / time.Millisecond)
		if budget%time.Millisecond != 0 {
			milliseconds++
		}
	}
	if milliseconds >= uint64(windows.INFINITE) {
		milliseconds = uint64(windows.INFINITE) - 1
	}
	event, waitErr := windows.WaitForSingleObject(pi.Process, uint32(milliseconds))
	if waitErr != nil {
		waitErr = fmt.Errorf("pty: wait for suspended-process rollback: %w", waitErr)
	} else if event != windows.WAIT_OBJECT_0 {
		waitErr = fmt.Errorf("pty: suspended-process rollback unconfirmed (wait event %d)", event)
	}
	if killErr != nil {
		if waitErr == nil && errors.Is(killErr, windows.ERROR_ACCESS_DENIED) {
			killErr = nil // TerminateProcess raced a confirmed process exit.
		} else {
			killErr = fmt.Errorf("pty: terminate suspended process: %w", killErr)
		}
	}
	return errors.Join(killErr, waitErr, closeWindowsHandle("primary thread", pi.Thread),
		closeWindowsHandle("process", pi.Process), closeWindowsHandle("job", job))
}

// Spawn allocates a ConPTY pseudoconsole and starts the given command.
// The returned Process must be closed to prevent resource leaks.
//
// On Windows, the pseudoconsole is created with two anonymous pipes:
// one for writing input to the child, one for reading output from the
// child. Process.ptyFile is the output read end; Process.writeFile is
// the input write end.
func Spawn(ctx context.Context, cfg SpawnConfig) (*Process, error) {
	return spawnConPTY(ctx, cfg, func(name string) error {
		return conPTYKernel32.NewProc(name).Find()
	}, windows.CreatePipe)
}

func spawnConPTY(ctx context.Context, cfg SpawnConfig, findAPI func(string) error,
	createPipe func(*windows.Handle, *windows.Handle, *windows.SecurityAttributes, uint32) error,
) (*Process, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg.Command == "" {
		return nil, errors.New("pty: command is required")
	}
	cfg.applyDefaults()
	// x/sys's ConPTY wrappers call LazyProc.Addr, which panics when the
	// procedure is absent. Resolve the entire lifecycle before allocating
	// pipes: a host may lack creation, resizing, or the teardown operation.
	for _, name := range []string{"CreatePseudoConsole", "ResizePseudoConsole", "ClosePseudoConsole"} {
		if err := findAPI(name); err != nil {
			return nil, fmt.Errorf("pty: resolve ConPTY procedure %s: %w", name, err)
		}
	}

	// Create two anonymous pipes for ConPTY I/O.
	// Input pipe: parent writes → inputWriteHandle, child reads ← inputReadHandle.
	// Output pipe: child writes → outputWriteHandle, parent reads ← outputReadHandle.
	var inputReadHandle, inputWriteHandle windows.Handle
	var outputReadHandle, outputWriteHandle windows.Handle

	if err := createPipe(&inputReadHandle, &inputWriteHandle, nil, 0); err != nil {
		return nil, fmt.Errorf("pty: CreatePipe (input): %w", err)
	}
	if err := createPipe(&outputReadHandle, &outputWriteHandle, nil, 0); err != nil {
		return nil, errors.Join(fmt.Errorf("pty: CreatePipe (output): %w", err),
			closeWindowsHandle("input read", inputReadHandle), closeWindowsHandle("input write", inputWriteHandle))
	}

	// Create the pseudoconsole. ConPTY reads from inputReadHandle and
	// writes to outputWriteHandle.
	size := windows.Coord{X: int16(cfg.Cols), Y: int16(cfg.Rows)}
	var pconsole windows.Handle
	if err := windows.CreatePseudoConsole(size, inputReadHandle, outputWriteHandle, 0, &pconsole); err != nil {
		return nil, errors.Join(fmt.Errorf("pty: CreatePseudoConsole: %w", err),
			closeWindowsHandle("input read", inputReadHandle), closeWindowsHandle("input write", inputWriteHandle),
			closeWindowsHandle("output read", outputReadHandle), closeWindowsHandle("output write", outputWriteHandle))
	}

	// Close the PTY-end output handle — the ConPTY has its own copy.
	// Keep inputReadHandle open for the ConPTY's input reader thread.
	if err := closeWindowsHandle("output write", outputWriteHandle); err != nil {
		outputErr := closeWindowsHandle("output read", outputReadHandle)
		windows.ClosePseudoConsole(pconsole)
		return nil, errors.Join(err, outputErr,
			closeWindowsHandle("input read", inputReadHandle), closeWindowsHandle("input write", inputWriteHandle))
	}

	proc, err := spawnWithConPTY(ctx, cfg, pconsole, inputWriteHandle, outputReadHandle, inputReadHandle)
	if err != nil {
		// Abort capture before console teardown; ClosePseudoConsole can flush
		// synchronously even when the primary thread was never resumed.
		outputErr := closeWindowsHandle("output read", outputReadHandle)
		windows.ClosePseudoConsole(pconsole)
		return nil, errors.Join(err, outputErr,
			closeWindowsHandle("input read", inputReadHandle), closeWindowsHandle("input write", inputWriteHandle))
	}
	return proc, nil
}

// spawnWithConPTY creates the child process attached to the given ConPTY.
// On success, ownership of pconsole, inputWrite, and outputRead is
// transferred to the returned Process. The inputRead handle is retained
// (stored on the process handle) and closed later by closeConPTY() when the
// pseudoconsole is torn down; keeping it open for the ConPTY's lifetime avoids
// prematurely severing the input pipe (see the retention note in Spawn above).
func spawnWithConPTY(ctx context.Context, cfg SpawnConfig, pconsole, inputWrite, outputRead, inputRead windows.Handle) (*Process, error) {
	// Set up the process thread attribute list with the pseudoconsole.
	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, fmt.Errorf("pty: NewProcThreadAttributeList: %w", err)
	}
	defer attrList.Delete()

	if err := attrList.Update(
		windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		// Pass the HPCON handle value as lpValue. HPCON is typedef VOID*,
		// so the handle value IS a pointer. We use unsafe.Add to convert
		// the handle to unsafe.Pointer without triggering go vet's
		// unsafeptr analyzer (HPCON is a kernel handle, not a Go pointer).
		unsafe.Add(unsafe.Pointer(nil), uintptr(pconsole)),
		unsafe.Sizeof(pconsole),
	); err != nil {
		return nil, fmt.Errorf("pty: ProcThreadAttributeList.Update: %w", err)
	}

	// Keep ordinary executable paths opaque on Windows. A command without
	// explicit arguments may be an absolute or cfg.Dir-relative path containing
	// spaces. Only parse it as a command line when it is not an existing path;
	// use Windows' own CommandLineToArgvW rules so backslashes in paths remain
	// literal rather than being treated as POSIX escapes.
	command, args := cfg.Command, cfg.Args
	if len(args) == 0 && strings.ContainsAny(command, " \t\n") {
		pathName := strings.TrimSpace(command)
		if len(pathName) >= 2 && ((pathName[0] == '"' && pathName[len(pathName)-1] == '"') || (pathName[0] == '\'' && pathName[len(pathName)-1] == '\'')) {
			pathName = pathName[1 : len(pathName)-1]
		}
		if cfg.Dir != "" && !filepath.IsAbs(pathName) {
			pathName = filepath.Join(cfg.Dir, pathName)
		}
		pathExists := false
		if _, statErr := os.Stat(pathName); statErr == nil {
			pathExists = true
		} else if _, lookErr := osexec.LookPath(pathName); lookErr == nil {
			// LookPath covers bare executable names resolved through PATH and PATHEXT.
			pathExists = true
		}
		if !pathExists {
			parts, parseErr := windows.DecomposeCommandLine(command)
			if parseErr != nil {
				return nil, fmt.Errorf("pty: invalid command line: %w", parseErr)
			}
			if len(parts) == 0 || parts[0] == "" {
				return nil, errors.New("pty: empty command after splitting")
			}
			command, args = parts[0], parts[1:]
		}
	}

	if command == "" {
		return nil, errors.New("pty: command is required")
	}
	cmdLine := buildCommandLine(command, args)
	cmdLinePtr, err := syscall.UTF16PtrFromString(cmdLine)
	if err != nil {
		return nil, fmt.Errorf("pty: invalid command line: %w", err)
	}

	// Build the UTF-16 environment block: parent env plus overrides, or
	// exactly the configured keys plus TERM when EnvReplace is set.
	env := os.Environ()
	if cfg.EnvReplace {
		env = nil
	}
	env = append(env, "TERM="+cfg.Term)
	for k, v := range cfg.Env {
		env = append(env, k+"="+v)
	}
	envBlock, err := createEnvBlock(env)
	if err != nil {
		return nil, fmt.Errorf("pty: invalid environment: %w", err)
	}

	// Working directory.
	var dirPtr *uint16
	if cfg.Dir != "" {
		dirPtr, err = syscall.UTF16PtrFromString(cfg.Dir)
		if err != nil {
			return nil, fmt.Errorf("pty: invalid directory: %w", err)
		}
	}

	// Create the child process with the extended startup info.
	//
	// STARTF_USESTDHANDLES (with hStd* left NULL) is REQUIRED here, and the
	// reason is subtle. With bInheritHandles=FALSE (below), Windows'
	// NtCreateUserProcess applies a legacy fallback that DUPLICATES the
	// parent's standard handles into a console-app child (a ConPTY child
	// qualifies). ConPTY's own cleanup (CONSOLE_USING_PTY_REFERENCE ->
	// ConsoleCloseIfConsoleHandle) only discards duplicated *console* handles,
	// NOT pipe/file handles — so when the parent's stdout is a pipe or file
	// (e.g. under `go test`, or any redirected/headless caller), the child
	// would inherit a working handle to the PARENT's stdout, bypass the
	// pseudoconsole entirely, and the ConPTY output pipe would never reach
	// EOF — deadlocking the read on child exit (reproduced: TestConPTY_Smoke
	// and TestCaptureAgentHandle_* fail/hang when this flag is removed).
	//
	// STARTF_USESTDHANDLES + NULL hStd* forces the child's standard-handle
	// slots to NULL, bypassing the duplication fallback; the pseudoconsole
	// attach then opens fresh ConDrv handles bound to conhost's screen buffer,
	// restoring correct output capture and a clean EOF on exit. This is the
	// canonical ConPTY pattern — Microsoft's own node-pty sets exactly this
	// combination ("VERY IMPORTANT that [bInheritHandles] is false"), as does
	// charmbracelet/x/conpty. The MS EchoCon sample omits the flag only
	// because it assumes a console-attached parent whose handles the cleanup
	// can discard. Refs: microsoft/terminal#15814 (DHowett, eryksun);
	// rprichard/win32-console-docs (CreateProcess rule 4 vs 6); vim/vim#19589.
	// Do NOT remove this flag without re-validating ConPTY capture on Windows.
	si := windows.StartupInfoEx{
		StartupInfo: windows.StartupInfo{
			Cb:    uint32(unsafe.Sizeof(windows.StartupInfoEx{})),
			Flags: windows.STARTF_USESTDHANDLES,
		},
		ProcThreadAttributeList: attrList.List(),
	}
	var pi windows.ProcessInformation

	// No handle is inheritable. The primary thread remains suspended until
	// assignment to our non-breakaway job succeeds, so user code cannot spawn
	// descendants outside the container during admission.
	job, tree, err := newWindowsProcessTree()
	if err != nil {
		return nil, err
	}

	if err := windows.CreateProcess(
		nil,        // lpApplicationName — parsed from cmdLine
		cmdLinePtr, // lpCommandLine
		nil,        // lpProcessAttributes
		nil,        // lpThreadAttributes
		false,      // bInheritHandles
		windows.CREATE_SUSPENDED|windows.CREATE_UNICODE_ENVIRONMENT|windows.EXTENDED_STARTUPINFO_PRESENT,
		envBlock, // lpEnvironment
		dirPtr,   // lpCurrentDirectory
		&si.StartupInfo,
		&pi,
	); err != nil {
		return nil, errors.Join(fmt.Errorf("pty: CreateProcess %q: %w", cfg.Command, err), closeWindowsHandle("job", job))
	}
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		return nil, errors.Join(fmt.Errorf("pty: assign process to job: %w", err), rollbackSuspendedProcess(pi, job, cfg.CloseForceWait))
	}
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(err, rollbackSuspendedProcess(pi, job, cfg.CloseForceWait))
	}
	previous, err := windows.ResumeThread(pi.Thread)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("pty: resume primary thread: %w", err), rollbackSuspendedProcess(pi, job, cfg.CloseForceWait))
	}
	if previous > 1 {
		return nil, errors.Join(fmt.Errorf("pty: primary thread remained suspended (count %d)", previous), rollbackSuspendedProcess(pi, job, cfg.CloseForceWait))
	}
	// User code now owns resources. Any later startup diagnostic must travel
	// with the returned Process; returning a nil owner would permit callers to
	// release its working directory while the child is still running.
	startupErr := closeWindowsHandle("primary thread", pi.Thread)

	// Wrap pipe handles as os.File for Go's I/O runtime.
	outputFile := os.NewFile(uintptr(outputRead), "|0")
	inputFile := os.NewFile(uintptr(inputWrite), "|1")

	handle := &windowsProcessHandle{
		process:   pi.Process,
		pid:       pi.ProcessId,
		conPTY:    pconsole,
		inputRead: inputRead,
		tree:      tree,
	}
	if startupErr != nil {
		handle.thread = pi.Thread
	}
	done := make(chan struct{})

	proc := &Process{
		ptyFile:           outputFile,
		writeFile:         inputFile,
		done:              done,
		cmd:               handle,
		tree:              tree,
		processRelease:    handle.releaseProcess,
		exitCode:          -1,
		writeTimeout:      cfg.WriteTimeout,
		closeGracefulWait: cfg.CloseGracePeriod,
		closeForceWait:    cfg.CloseForceWait,
	}
	var cancelErr error
	cancelDone := make(chan struct{})
	stopCancel := context.AfterFunc(ctx, func() {
		defer close(cancelDone)
		cancelErr = handle.Signal(syscall.SIGKILL)
	})

	// Background goroutine: wait for process exit and extract exit code.
	// The waiter owns the process handle through status collection and the
	// cancellation hook. finishWait releases it, terminates any remaining job
	// members, and confirms job completion before publishing done.
	go func() {
		defer proc.finishWait()
		waitErr := handle.Wait()

		var exitCode uint32
		if waitErr == nil {
			if err := windows.GetExitCodeProcess(handle.process, &exitCode); err != nil {
				waitErr = fmt.Errorf("pty: GetExitCodeProcess: %w", err)
			}
		}
		if !stopCancel() {
			<-cancelDone
		}
		proc.mu.Lock()
		defer proc.mu.Unlock()
		if waitErr != nil {
			proc.exitCode = -1
		} else {
			proc.exitCode = int(exitCode)
		}
		proc.exitErr = errors.Join(waitErr, cancelErr, startupErr)
	}()

	return proc, nil
}

// platformResize resizes the ConPTY using ResizePseudoConsole.
// Must be called with p.mu held; Process.Resize enforces p.closed before
// calling platformResize, so a closed process already returns ErrClosed.
func (p *Process) platformResize(rows, cols uint16) error {
	h, ok := p.cmd.(*windowsProcessHandle)
	if !ok {
		return ErrNotSupported
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conPTY == 0 {
		return ErrNotSupported
	}
	size := windows.Coord{X: int16(cols), Y: int16(rows)}
	return windows.ResizePseudoConsole(h.conPTY, size)
}

// platformClose releases the console's handles. The process handle has a
// separate owner: even when Close reaches its force-kill deadline, the native
// waiter and cancellation callback must finish before that handle is released.
func (p *Process) platformClose() error {
	if h, ok := p.cmd.(*windowsProcessHandle); ok {
		h.closeConPTY()
		return h.closeInputRead()
	}
	return nil
}

func (h *windowsProcessHandle) releaseProcess() error {
	// Only the native waiter calls this, after GetExitCodeProcess and after
	// joining cancellation. Signals use the job, never this released handle.
	err := errors.Join(closeWindowsHandle("primary thread", h.thread), closeWindowsHandle("process", h.process))
	h.thread = 0
	h.process = 0
	return err
}

// platformClosePseudoConsole closes the ConPTY pseudoconsole handle
// without closing the process or output file. This triggers the ConPTY
// to flush its internal buffer to the output pipe and close the pipe's
// write end, causing Read() to return remaining data followed by EOF.
// Thread-safe via closeConPTY's internal mutex.
//
// If the child is still running, closing the pseudoconsole can abort its
// initialization with STATUS_DLL_INIT_FAILED (0xC0000142, observed as
// exit 3221225794 in TestProcess_ClosePseudoConsole_ConPTY). The flush is
// only required after the child has exited, when the ConPTY output pipe
// otherwise remains open and ReadLoop would block forever. Callers such
// as capture.go already invoke ClosePseudoConsole after Wait; this guard
// makes pre-Wait calls (and concurrent idempotent calls) a no-op in the
// running state, deferring the close to platformClose after <-done, while
// preserving immediate close semantics for the post-exit flush.
func (p *Process) platformClosePseudoConsole() {
	select {
	case <-p.done:
	default:
		return
	}
	if h, ok := p.cmd.(*windowsProcessHandle); ok {
		h.closeConPTY()
	}
}

// buildCommandLine constructs a Windows command line string. The executable
// is always escaped, including when there are no arguments: CreateProcess is
// called without lpApplicationName, so an unquoted absolute path containing
// spaces would otherwise be parsed as multiple tokens. Callers that need a
// pre-formed command line must split it into Command and Args first.
func buildCommandLine(name string, args []string) string {
	var b strings.Builder
	b.WriteString(syscall.EscapeArg(name))
	for _, a := range args {
		b.WriteByte(' ')
		b.WriteString(syscall.EscapeArg(a))
	}
	return b.String()
}

// createEnvBlock builds a UTF-16 encoded environment block for
// CreateProcess with CREATE_UNICODE_ENVIRONMENT. Each entry is
// null-terminated, and the block ends with a double null terminator.
func createEnvBlock(env []string) (*uint16, error) {
	if len(env) == 0 {
		block := []uint16{0, 0}
		return &block[0], nil
	}
	env = dedupEnv(env)
	slices.SortFunc(env, func(a, b string) int {
		aKey, _, _ := strings.Cut(a, "=")
		bKey, _, _ := strings.Cut(b, "=")
		return strings.Compare(strings.ToUpper(aKey), strings.ToUpper(bKey))
	})
	var b []uint16
	for _, s := range env {
		u, err := syscall.UTF16FromString(s)
		if err != nil {
			return nil, err
		}
		b = append(b, u...) // includes null terminator per entry
	}
	b = append(b, 0) // double null terminator ending the block
	return &b[0], nil
}

func dedupEnv(env []string) []string {
	out := make([]string, 0, len(env))
	seen := make(map[string]struct{}, len(env))
	for i := len(env) - 1; i >= 0; i-- {
		key, _, _ := strings.Cut(env[i], "=")
		folded := strings.ToUpper(key)
		if _, ok := seen[folded]; ok {
			continue
		}
		seen[folded] = struct{}{}
		out = append(out, env[i])
	}
	slices.Reverse(out)
	return out
}
