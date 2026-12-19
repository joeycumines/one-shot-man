//go:build unix

package exec

import (
	"os"
	osexec "os/exec"
)

// sharedProcessTree owns a child that runs in this process's own process group.
// Signaling that group would signal this process and its pipeline siblings, so
// only the direct child is ever signaled, and its descendants are left alone on
// exit, exactly as when a shell runs the command in the foreground.
type sharedProcessTree struct{}

func (sharedProcessTree) attach(*osexec.Cmd) error { return nil }

func (sharedProcessTree) kill(cmd *osexec.Cmd) error { return cmd.Process.Kill() }

// signal relies on os.Process to serialize delivery with the reap, so the PID
// cannot be reused underneath it.
func (sharedProcessTree) signal(cmd *osexec.Cmd, sig os.Signal) error {
	return cmd.Process.Signal(sig)
}

func (sharedProcessTree) close(*osexec.Cmd) error { return nil }
