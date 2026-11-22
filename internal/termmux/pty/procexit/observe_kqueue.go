//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package procexit

import (
	"errors"
	"os"
	"runtime"
	"syscall"
)

func observeProcess(process *os.Process) (observed bool, err error) {
	kq, err := syscall.Kqueue()
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, syscall.Close(kq)) }()
	change := syscall.Kevent_t{
		Ident: uint64(process.Pid), Filter: int16(syscall.EVFILT_PROC),
		Flags: syscall.EV_ADD | syscall.EV_ENABLE, Fflags: uint32(syscall.NOTE_EXIT),
	}
	if _, err := syscall.Kevent(kq, []syscall.Kevent_t{change}, nil, nil); err != nil {
		if runtime.GOOS == "darwin" && errors.Is(err, syscall.ESRCH) {
			// XNU's filt_procattach returns ESRCH when proc_find excludes a
			// dead process. Successful Start rules out its other excluded
			// state (creation unfinished), and proc_find retries an exec
			// replacement. Under Observe's exclusive, unreaped-child contract,
			// the original child therefore exited and still reserves its PID.
			// Permission failures are EACCES. This inference is Darwin-only:
			// other BSDs require their actual NOTE_EXIT notification.
			// See apple-oss-distributions/xnu revision
			// f6217f891ac0bb64f3d375211650a4c1ff8ca1ea, bsd/kern/
			// kern_event.c:filt_procattach, kern_proc.c:proc_find and
			// pinsertchild, and kern_fork.c:cloneproc.
			return true, nil
		}
		return false, err
	}
	events := make([]syscall.Kevent_t, 1)
	for {
		n, err := syscall.Kevent(kq, nil, events, nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return false, err
		}
		if n > 0 && events[0].Fflags&uint32(syscall.NOTE_EXIT) != 0 {
			return true, nil
		}
	}
}
