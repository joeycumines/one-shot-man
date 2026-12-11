package pty

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// ownedProcessTree owns a native process container whose identity remains valid
// after its leader exits. Windows installs Job Object operations here; Unix
// process groups require a different, pre-reap lifetime boundary.
// Native operations are serialized with final release, never with a wait.
type ownedProcessTree struct {
	mu        sync.Mutex
	complete  chan struct{}
	closed    bool
	closeErr  error
	terminate func() error
	empty     func() (bool, error)
	release   func() error
}

func (t *ownedProcessTree) kill() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return os.ErrProcessDone
	}
	return t.terminate()
}

// close keeps the container handle alive until membership is observed empty,
// or the force-wait budget expires. A failed probe/kill/release is never proof
// of cleanup. The same result is retained for concurrent or later callers.
func (t *ownedProcessTree) close(wait time.Duration) error {
	t.mu.Lock()
	if complete := t.complete; complete != nil {
		t.mu.Unlock()
		<-complete
		return t.closeErr
	}
	t.complete = make(chan struct{})
	complete := t.complete
	t.closeErr = errors.New("pty: process-tree teardown did not complete")
	t.mu.Unlock()
	defer close(complete)

	var err error
	if killErr := t.kill(); killErr != nil {
		err = fmt.Errorf("pty: terminate process tree: %w", killErr)
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		t.mu.Lock()
		empty, probeErr := t.empty()
		t.mu.Unlock()
		if probeErr != nil {
			err = errors.Join(err, fmt.Errorf("pty: query process-tree completion: %w", probeErr))
			break
		}
		if empty {
			break
		}
		select {
		case <-tick.C:
			continue
		case <-deadline.C:
			// Prefer a recorded completion over a concurrently firing deadline.
			t.mu.Lock()
			empty, probeErr = t.empty()
			t.mu.Unlock()
			if probeErr != nil {
				err = errors.Join(err, fmt.Errorf("pty: query process-tree completion: %w", probeErr))
			} else if !empty {
				err = errors.Join(err, fmt.Errorf("pty: process-tree termination unconfirmed after %s", wait))
			}
		}
		break
	}

	t.mu.Lock()
	t.closed = true
	if releaseErr := t.release(); releaseErr != nil {
		err = errors.Join(err, fmt.Errorf("pty: release process-tree handle: %w", releaseErr))
	}
	t.mu.Unlock()
	t.closeErr = err
	return err
}
