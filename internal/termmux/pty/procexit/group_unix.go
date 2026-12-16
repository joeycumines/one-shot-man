//go:build unix

package procexit

import (
	"errors"
	"fmt"
	"syscall"
)

// GroupAbsent checks whether a process group holds any live process this
// process could signal. It sends only signal 0, so it is safe after the
// leader's PID has been released. This says nothing about escaped descendants.
//
// EPERM counts as absent: the kernel reports it when no member of the group
// can be signaled by this process, and a live member of the group we owned
// would be our own child or descendant and therefore signalable. Darwin
// reports EPERM for a group holding only an exited, unreaped leader's zombie,
// and a reused group ID owned by another user reports it too; in both cases no
// live member of ours remains, and a reused ID must not be reported against the
// old group.
func GroupAbsent(pid int) error {
	if pid <= 0 {
		return errors.New("query process group: invalid leader PID")
	}
	err := syscall.Kill(-pid, 0)
	if errors.Is(err, syscall.ESRCH) || errors.Is(err, syscall.EPERM) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("query process group %d after reap: %w", pid, err)
	}
	return fmt.Errorf("process group %d still exists after reap; cleanup is unconfirmed", pid)
}
