package procexit

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func observeProcess(process *os.Process) (bool, error) {
	// The owner's os.Process handle keeps the process object alive while
	// this additional synchronization handle observes its exit.
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(process.Pid))
	if err != nil {
		return false, fmt.Errorf("open child process for pre-reap wait: %w", err)
	}
	state, waitErr := windows.WaitForSingleObject(handle, windows.INFINITE)
	closeErr := windows.CloseHandle(handle)
	if waitErr != nil {
		return false, errors.Join(fmt.Errorf("wait for child process exit: %w", waitErr), closeErr)
	}
	if state != windows.WAIT_OBJECT_0 {
		return false, errors.Join(fmt.Errorf("wait for child process exit: unexpected event %d", state), closeErr)
	}
	if closeErr != nil {
		return true, fmt.Errorf("close child process wait handle: %w", closeErr)
	}
	return true, nil
}
