//go:build unix

package procexit

import (
	"errors"
	"fmt"
	"syscall"
)

// GroupAbsent checks whether a process group no longer exists. It sends only
// signal 0, so it is safe after the leader's PID has been released. A reused
// group ID can cause a conservative error, but cannot authorize a destructive
// signal against the replacement. This says nothing about escaped descendants.
func GroupAbsent(pid int) error {
	if pid <= 0 {
		return errors.New("query process group: invalid leader PID")
	}
	err := syscall.Kill(-pid, 0)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("query process group %d after reap: %w", pid, err)
	}
	return fmt.Errorf("process group %d still exists after reap; cleanup is unconfirmed", pid)
}
