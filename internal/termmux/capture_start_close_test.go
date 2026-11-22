package termmux

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/joeycumines/one-shot-man/internal/termmux/pty"
)

func TestCaptureSession_CloseWaitsForPendingStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cs := NewCaptureSession(CaptureConfig{})
		entered, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
		started, closed := make(chan error, 1), make(chan error, 1)
		go func() {
			started <- cs.start(context.Background(), func(ctx context.Context, _ pty.SpawnConfig) (*pty.Process, error) {
				close(entered)
				<-ctx.Done()
				close(cancelled)
				<-release
				return nil, ctx.Err()
			})
		}()
		<-entered
		go func() { closed <- cs.Close() }()
		<-cancelled
		synctest.Wait()
		var closeErr error
		early := false
		select {
		case closeErr = <-closed:
			early = true
			t.Errorf("Close returned %v before the pending Spawn finished", closeErr)
		default:
		}
		close(release)
		if err := <-started; !errors.Is(err, context.Canceled) {
			t.Fatalf("Start = %v, want cancellation", err)
		}
		if !early {
			closeErr = <-closed
		}
		if closeErr != nil {
			t.Fatalf("Close after a failed spawn = %v", closeErr)
		}
		if code, err := cs.Wait(); code != -1 || !errors.Is(err, context.Canceled) {
			t.Fatalf("failed Start completion = (%d, %v)", code, err)
		}
	})
}

// Native startup can unwind through a recovered platform panic or Goexit.
// Neither path returns through Start's ordinary error handling, but it must
// release a Close already waiting for admission and retain failed cleanup.
func TestCaptureSession_AbnormalStartReleasesClose(t *testing.T) {
	for _, exit := range []string{"panic", "goexit"} {
		for _, concurrent := range []bool{false, true} {
			name := exit + "/late_close"
			if concurrent {
				name = exit + "/concurrent_close"
			}
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					cs := NewCaptureSession(CaptureConfig{})
					entered, release := make(chan struct{}), make(chan struct{})
					unwound := make(chan any, 1)
					closed := make(chan error, 1)
					panicValue := errors.New("native procedure resolution panicked")
					var childCtx context.Context
					returned := false
					go func() {
						defer func() { unwound <- recover() }()
						_ = cs.start(context.Background(), func(ctx context.Context, _ pty.SpawnConfig) (*pty.Process, error) {
							childCtx = ctx
							close(entered)
							<-release
							if exit == "panic" {
								panic(panicValue)
							}
							runtime.Goexit()
							return nil, nil
						})
						returned = true
					}()
					<-entered
					if concurrent {
						go func() { closed <- cs.Close() }()
						<-childCtx.Done()
						synctest.Wait()
						select {
						case err := <-closed:
							t.Fatalf("Close returned before native startup unwound: %v", err)
						default:
						}
					}
					close(release)
					synctest.Wait()

					// Rescue a broken implementation after recording failure, so this
					// regression never strands a goroutine or the enclosing test.
					select {
					case <-cs.startDone:
					default:
						t.Error("abnormal startup left the start barrier open")
						cs.cancel()
						cs.closeDone()
						close(cs.startDone)
					}
					gotPanic := <-unwound
					if returned || (exit == "panic" && gotPanic != panicValue) || (exit == "goexit" && gotPanic != nil) {
						t.Fatalf("startup changed unwind semantics: returned=%t panic=%v", returned, gotPanic)
					}
					if childCtx.Err() != context.Canceled {
						t.Errorf("abnormal startup did not cancel its native context: %v", childCtx.Err())
					}
					var closeErr error
					if concurrent {
						closeErr = <-closed
					} else {
						closeErr = cs.Close()
					}
					if closeErr == nil || !strings.Contains(closeErr.Error(), "startup") {
						t.Errorf("Close must retain abnormal startup failure: %v", closeErr)
					}
					if cs.Close() != closeErr {
						t.Error("later Close replaced the first teardown outcome")
					}
					if code, err := cs.Wait(); code != -1 || err == nil || !strings.Contains(err.Error(), "startup") {
						t.Errorf("abnormal startup completion = (%d, %v), want failed startup", code, err)
					}
					if err := cs.Start(context.Background()); err == nil {
						t.Fatal("abnormal startup allowed the session to be restarted")
					}
				})
			})
		}
	}
}

func TestCaptureSession_CloseDuringStartPreservesCleanupError(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a native PTY process")
	}
	command, args := "sh", []string{"-c", "exit 0"}
	if runtime.GOOS == "windows" {
		command, args = "cmd.exe", []string{"/d", "/c", "exit 0"}
	}
	cs := NewCaptureSession(CaptureConfig{Command: command, Args: args})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	spawned, cancelled, release := make(chan *pty.Process, 1), make(chan struct{}), make(chan struct{})
	defer close(release)
	started, closed := make(chan error, 1), make(chan error, 1)
	go func() {
		started <- cs.start(ctx, func(ctx context.Context, cfg pty.SpawnConfig) (*pty.Process, error) {
			proc, err := pty.Spawn(ctx, cfg)
			if err != nil {
				return nil, err
			}
			spawned <- proc
			<-ctx.Done()
			close(cancelled)
			<-release
			return proc, nil
		})
	}()
	var proc *pty.Process
	select {
	case proc = <-spawned:
	case err := <-started:
		t.Fatalf("Spawn failed: %v", err)
	case <-ctx.Done():
		t.Fatal("Spawn did not finish")
	}
	go func() { closed <- cs.Close() }()
	<-cancelled
	// Inject a real cleanup error after the child started but before Start
	// can publish its handle. Both Start's rollback and Close must retain it.
	if err := proc.File().Close(); err != nil {
		t.Fatal(err)
	}
	release <- struct{}{}
	if err := <-started; !errors.Is(err, os.ErrClosed) || !strings.Contains(err.Error(), "closed while starting") {
		t.Fatalf("Start discarded its rollback failure: %v", err)
	}
	closeErr := <-closed
	if !errors.Is(closeErr, os.ErrClosed) || cs.Close() != closeErr {
		t.Fatalf("Close discarded or replaced its first failure: %v", closeErr)
	}
}
