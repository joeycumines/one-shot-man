package pty

import (
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestOwnedProcessTree_Close(t *testing.T) {
	killFailure := errors.New("job termination failed")
	queryFailure := errors.New("job query failed")
	releaseFailure := errors.New("job release failed")
	for _, tc := range []struct {
		name       string
		killErr    error
		queryErr   error
		releaseErr error
		neverEmpty bool
	}{
		{name: "descendants_exit"},
		{name: "kill_failure", killErr: killFailure},
		{name: "query_failure", queryErr: queryFailure},
		{name: "release_failure", releaseErr: releaseFailure},
		{name: "completion_timeout", neverEmpty: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				kills, releases := 0, 0
				tree := &ownedProcessTree{
					terminate: func() error { kills++; return tc.killErr },
					empty: func() (bool, error) {
						return !tc.neverEmpty && time.Since(start) >= 30*time.Millisecond, tc.queryErr
					},
					release: func() error { releases++; return tc.releaseErr },
				}
				const budget = 100 * time.Millisecond
				err := tree.close(budget)
				for _, want := range []error{tc.killErr, tc.queryErr, tc.releaseErr} {
					if want != nil && !errors.Is(err, want) {
						t.Fatalf("Close lost native error %v: %v", want, err)
					}
				}
				if tc.neverEmpty {
					if err == nil || !strings.Contains(err.Error(), "termination unconfirmed") || time.Since(start) != budget {
						t.Fatalf("incomplete tree returned (%v) after %s", err, time.Since(start))
					}
				} else if tc.killErr == nil && tc.queryErr == nil && tc.releaseErr == nil && err != nil {
					t.Fatalf("confirmed tree cleanup failed: %v", err)
				}
				if again := tree.close(budget); again != err || kills != 1 || releases != 1 {
					t.Fatalf("tree repeated native teardown: err=%v again=%v kills=%d releases=%d", err, again, kills, releases)
				}
				if err := tree.kill(); !errors.Is(err, os.ErrProcessDone) || kills != 1 {
					t.Fatalf("signal used released tree handle: err=%v kills=%d", err, kills)
				}
			})
		})
	}
}

func TestProcess_WaitIncludesTreeCompletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		released := false
		entered := make(chan struct{})
		var enteredOnce sync.Once
		var empty atomic.Bool
		releaseFailure := errors.New("tree close failed")
		proc := &Process{done: make(chan struct{}), exitCode: 17, closeForceWait: time.Second}
		proc.processRelease = func() error { released = true; return nil }
		proc.tree = &ownedProcessTree{
			terminate: func() error {
				if !released {
					t.Error("job termination retained the direct process handle")
				}
				return nil
			},
			empty: func() (bool, error) {
				enteredOnce.Do(func() { close(entered) })
				return empty.Load(), nil
			},
			release: func() error { return releaseFailure },
		}
		go proc.finishWait()
		<-entered
		joined := make(chan error, 1)
		go func() { joined <- proc.tree.close(time.Second) }()
		synctest.Wait()
		select {
		case <-proc.done:
			t.Fatal("Wait published completion before descendants were confirmed stopped")
		default:
		}
		select {
		case err := <-joined:
			t.Fatalf("concurrent tree close did not join: %v", err)
		default:
		}
		empty.Store(true)
		if code, err := proc.Wait(); code != 17 || !errors.Is(err, releaseFailure) {
			t.Fatalf("Wait lost direct status or tree failure: (%d, %v)", code, err)
		}
		if err := <-joined; !errors.Is(err, releaseFailure) {
			t.Fatalf("tree close lost first failure: %v", err)
		}
		if err := proc.Close(); !errors.Is(err, releaseFailure) {
			t.Fatalf("Close authorized resource deletion after tree failure: %v", err)
		}
	})
}
