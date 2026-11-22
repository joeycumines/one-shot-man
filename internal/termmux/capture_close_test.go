package termmux

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestCaptureSession_CloseSharesCompletion(t *testing.T) {
	for _, drainTimeout := range []bool{false, true} {
		name := "success"
		if drainTimeout {
			name = "drain_timeout"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cs := NewCaptureSession(CaptureConfig{DrainTimeout: time.Second})
				cs.started = true
				entered, release := make(chan struct{}), make(chan struct{})
				calls := 0
				cs.cancel = func() {
					calls++
					close(entered)
					<-release
				}
				first, second := make(chan error, 1), make(chan error, 1)
				go func() { first <- cs.Close() }()
				<-entered
				go func() { second <- cs.Close() }()
				synctest.Wait()
				var secondErr error
				early := false
				select {
				case secondErr = <-second:
					early = true
					t.Errorf("concurrent Close returned %v before teardown completed", secondErr)
				default:
				}
				if !drainTimeout {
					cs.closeDone()
				}
				close(release)
				firstErr := <-first
				if !early {
					secondErr = <-second
				}
				if drainTimeout {
					if firstErr == nil || !strings.Contains(firstErr.Error(), "output drain timed out") {
						t.Fatalf("Close did not report the unfinished reader: %v", firstErr)
					}
				} else if firstErr != nil {
					t.Fatal(firstErr)
				}
				if secondErr != firstErr || cs.Close() != firstErr {
					t.Fatal("Close did not preserve its first result")
				}
				if calls != 1 {
					t.Fatalf("teardown ran %d times", calls)
				}
			})
		})
	}
}
