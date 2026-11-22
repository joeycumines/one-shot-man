// Package procexit observes an owned child's exit without consuming its wait
// status. The owner must not concurrently reap the child: the unreaped child
// keeps its process identity reserved until cleanup and the final wait finish.
package procexit

import (
	"errors"
	"os"
)

// Observe waits for an actual child-exit notification without reaping it.
// The process must be a successfully started, unreaped child, and the caller
// must exclusively own its wait status until Observe and subsequent cleanup
// finish. An arbitrary process obtained with os.FindProcess is not sufficient.
// A true result authorizes cleanup that relies on the still-reserved child
// identity. A false result never establishes that the child exited.
func Observe(process *os.Process) (bool, error) {
	if process == nil || process.Pid <= 0 {
		return false, errors.New("observe child exit: process is not started")
	}
	return observeProcess(process)
}
