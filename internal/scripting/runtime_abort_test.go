package scripting

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	goeventloop "github.com/joeycumines/go-eventloop"
	"github.com/joeycumines/goja"
	"github.com/joeycumines/one-shot-man/internal/testutil"
)

func TestRuntime_HostCancellationDiscardsQueuedJavaScript(t *testing.T) {
	if testing.Short() {
		t.Skip("runs live JavaScript runtimes")
	}
	for _, scheduled := range []struct{ name, script string }{
		{"promise", `Promise.resolve().then(queued);`},
		{"next_tick", `process.nextTick(queued);`},
		{"microtask", `queueMicrotask(queued);`},
		{"immediate", `setImmediate(queued);`},
		{"timer", `setTimeout(queued, 0);`},
	} {
		for _, parentCancellation := range []bool{false, true} {
			name := scheduled.name + "/close"
			if parentCancellation {
				name = scheduled.name + "/parent"
			}
			t.Run(name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				rt, err := NewRuntime(ctx)
				if err != nil {
					t.Fatal(err)
				}
				ready := make(chan struct{})
				var queuedCalls atomic.Int32
				if err := rt.SetGlobal("__abortReady", func() { close(ready) }); err != nil {
					t.Fatal(err)
				}
				if err := rt.SetGlobal("__abortQueued", func() { queuedCalls.Add(1) }); err != nil {
					t.Fatal(err)
				}
				scriptDone := make(chan error, 1)
				go func() {
					scriptDone <- rt.LoadScript("host-cancellation.js", `
						function queued() { __abortQueued(); while (true) {} }
						`+scheduled.script+`
						__abortReady(); while (true) {}
					`)
				}()
				select {
				case <-ready:
				case <-time.After(5 * time.Second):
					rt.Runtime().Interrupt(context.Canceled)
					_ = rt.Close()
					t.Fatal("script did not enter its main loop")
				}
				closed := make(chan error, 1)
				go func() {
					if parentCancellation {
						cancel()
					}
					err := rt.Close()
					<-rt.Done()
					closed <- err
				}()
				select {
				case err := <-closed:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(3 * time.Second):
					// Keep a failing regression from leaving a spinning VM behind.
					// This rescue is deliberately outside the runtime's abort path.
					rt.Runtime().Interrupt(context.Canceled)
					select {
					case <-closed:
					case <-time.After(5 * time.Second):
						t.Fatal("runtime did not close after the rescue interrupt")
					}
					t.Fatalf("host cancellation required a second interrupt; queued callbacks executed: %d", queuedCalls.Load())
				}
				if calls := queuedCalls.Load(); calls != 0 {
					t.Fatalf("%d queued JavaScript callbacks executed after host cancellation", calls)
				}
				select {
				case err := <-scriptDone:
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("LoadScript = %v, want caller cancellation", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("LoadScript did not release its caller")
				}
			})
		}
	}
}

// delayedParentContext makes the parent's published cancellation observable
// while holding its child propagation. The callback barrier models the actual
// Context contract: Done/Err can change before registered AfterFunc callbacks run.
type delayedParentContext struct {
	context.Context
	release <-chan struct{}
}

func (c delayedParentContext) Value(any) any { return nil }

func (c delayedParentContext) Err() error {
	if c.Context.Err() != nil {
		return context.Cause(c.Context)
	}
	return nil
}

func (c delayedParentContext) AfterFunc(fn func()) func() bool {
	return context.AfterFunc(c.Context, func() {
		<-c.release
		fn()
	})
}

func newDelayedParent(t *testing.T) (context.Context, context.CancelCauseFunc, func()) {
	t.Helper()
	ctx, cancel := context.WithCancelCause(context.Background())
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(func() {
		cancel(context.Canceled)
		unblock()
	})
	return delayedParentContext{Context: ctx, release: release}, cancel, unblock
}

func TestRuntime_ParentCancellationWinsDelayedPropagation(t *testing.T) {
	if testing.Short() {
		t.Skip("runs live JavaScript runtimes")
	}
	for _, reason := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(reason.Error(), func(t *testing.T) {
			ctx, cancel, unblock := newDelayedParent(t)
			rt, err := NewRuntime(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { unblock(); _ = rt.Close() }()
			if err := rt.LoadScript("exit-metadata.js", `process.exitCode = 19;`); err != nil {
				t.Fatal(err)
			}
			cancel(reason)
			if ctx.Err() != reason || rt.Ctx().Err() != nil {
				t.Fatal("parent cancellation was not held before child propagation")
			}
			finished := make(chan error, 1)
			go func() { rt.Wait(); finished <- nil }()
			terminalLifecycleResult(t, finished)
			if got := context.Cause(rt.Ctx()); got != reason {
				t.Fatalf("terminal cancellation cause = %v, want already-published caller error %v", got, reason)
			}
		})
	}
}

func TestRuntime_ClosePreservesPublishedDeadline(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a live JavaScript runtime")
	}
	ctx, cancel, unblock := newDelayedParent(t)
	rt, err := NewRuntime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { unblock(); _ = rt.Close() }()
	ready := make(chan struct{})
	if err := rt.SetGlobal("ready", func() { close(ready) }); err != nil {
		t.Fatal(err)
	}
	executed := make(chan error, 1)
	go func() { executed <- rt.LoadScript("deadline.js", `ready(); while (true) {}`) }()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("script did not start")
	}
	cancel(context.DeadlineExceeded)
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if err := terminalLifecycleResult(t, executed); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		t.Fatalf("LoadScript = %v, want original deadline", err)
	}
	if cause := context.Cause(rt.Ctx()); cause != context.DeadlineExceeded {
		t.Fatalf("runtime cancellation cause = %v, want deadline", cause)
	}
}

func TestEngine_ClosePreservesPublishedDeadline(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a live JavaScript engine")
	}
	ctx, cancel, unblock := newDelayedParent(t)
	engine, err := NewEngine(ctx, io.Discard, io.Discard, testutil.NewTestSessionID("test", t.Name()), "memory", nil, 0, slog.LevelInfo)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { unblock(); _ = engine.Close() }()
	ready := make(chan struct{})
	engine.SetGlobal("ready", func() { close(ready) })
	script := engine.LoadScriptString("deadline.js", `ready(); while (true) {}`)
	executed := make(chan error, 1)
	go func() { executed <- engine.ExecuteScript(script) }()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("script did not start")
	}
	cancel(context.DeadlineExceeded)
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	if err := terminalLifecycleResult(t, executed); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		t.Fatalf("ExecuteScript = %v, want original deadline", err)
	}
	if cause := context.Cause(engine.Ctx()); cause != context.DeadlineExceeded {
		t.Fatalf("engine cancellation cause = %v, want deadline", cause)
	}
}

func TestRuntime_EarlierCloseKeepsCancellationCause(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a live JavaScript runtime")
	}
	ctx, cancel, unblock := newDelayedParent(t)
	rt, err := NewRuntime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { unblock(); _ = rt.Close() }()
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	cancel(context.DeadlineExceeded)
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if cause := context.Cause(rt.Ctx()); cause != context.Canceled {
		t.Fatalf("later deadline replaced first Close cause: %v", cause)
	}
}

func TestEngine_ClosePreservesPublishedDeadlineDuringProgramWait(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a live JavaScript engine and BubbleTea program")
	}
	ctx, cancel, unblock := newDelayedParent(t)
	engine, err := NewEngine(ctx, io.Discard, io.Discard, testutil.NewTestSessionID("test", t.Name()), "memory", nil, 0, slog.LevelInfo)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer func() {
		releaseOnce.Do(func() { close(release) })
		unblock()
		_ = engine.Close()
	}()
	engine.SetGlobal("__deadlineProgramBlock", func() { close(entered); <-release })
	executed := startTerminalLifecycleTea(t, engine, `process.exitCode = 19;`, `__deadlineProgramBlock();`)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("BubbleTea Init did not enter its native barrier")
	}
	cancel(context.DeadlineExceeded)
	closed := make(chan error, 1)
	go func() { closed <- engine.Close() }()
	// Init cannot return yet, so this result necessarily comes from caller
	// cancellation of WaitForProgram rather than a completed program record.
	execErr := terminalLifecycleResult(t, executed)
	releaseOnce.Do(func() { close(release) })
	if err := terminalLifecycleResult(t, closed); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(execErr, context.DeadlineExceeded) || errors.Is(execErr, context.Canceled) {
		t.Fatalf("ExecuteScript after waiting for BubbleTea = %v, want original deadline", execErr)
	}
}

func TestRuntime_RunSyncPreservesExternalContextError(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a live JavaScript runtime")
	}
	rt, err := NewRuntime(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(context.DeadlineExceeded)
	called := false
	err = rt.RunSync(ctx, func(*goja.Runtime) error { called = true; return nil })
	if err != ctx.Err() || called {
		t.Fatalf("RunSync = %v, callback called = %v; want external ctx.Err (%v) without execution", err, called, ctx.Err())
	}
	if err := rt.RunSync(context.Background(), func(*goja.Runtime) error { return context.Canceled }); err != context.Canceled {
		t.Fatalf("RunSync replaced a real callback error: %v", err)
	}
}

func TestRuntime_CloseInterruptsNormalJavaScriptCleanup(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a live JavaScript runtime")
	}
	rt, err := NewRuntime(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	entered := make(chan struct{})
	if err := rt.SetGlobal("cleanupEntered", func() { close(entered) }); err != nil {
		t.Fatal(err)
	}
	if err := rt.LoadScript("normal-cleanup.js", `
		process.exitCode = 23;
		const timer = setTimeout(function() {}, 60000);
		Object.defineProperty(timer, '_onTimeout', {
			set() { cleanupEntered(); while (true) {} }
		});
	`); err != nil {
		t.Fatal(err)
	}
	if err := rt.Loop().Requests().Shutdown(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("normal JavaScript cleanup did not start")
	}
	closed := make(chan error, 1)
	go func() { closed <- rt.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		// A regression that retires the Runtime's interrupt hook before this
		// JavaScript cleanup must not leave the test's VM spinning forever.
		rt.Runtime().Abort(context.Canceled)
		terminalLifecycleResult(t, closed)
		t.Fatal("Runtime.Close retired its interrupt hook before JavaScript cleanup")
	}
	if code, set := rt.ExitCode(); code != 23 || !set {
		t.Fatalf("cleanup cancellation changed assigned status: %d, %v", code, set)
	}
	select {
	case <-rt.Done():
	default:
		t.Fatal("Close returned before terminal cleanup finished")
	}
}

func TestRuntime_HostCancellationDiscardsQueuedHostCallback(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a live JavaScript runtime")
	}
	rt, err := NewRuntime(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer func() {
		releaseOnce.Do(func() { close(release) })
		_ = rt.Close()
	}()
	if !rt.Run(func(*goja.Runtime) { close(entered); <-release }) {
		t.Fatal("owner callback was not admitted")
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("owner callback did not start")
	}
	var calls atomic.Int32
	if !rt.Run(func(*goja.Runtime) { calls.Add(1) }) {
		t.Fatal("queued callback was not admitted")
	}
	closed := make(chan error, 1)
	go func() { closed <- rt.Close() }()
	select {
	case <-rt.Ctx().Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not publish cancellation")
	}
	releaseOnce.Do(func() { close(release) })
	if err := terminalLifecycleResult(t, closed); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("%d queued host callbacks executed after cancellation", got)
	}
}

func TestRuntime_ConcurrentCloseJoinsNativeWorkers(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a live JavaScript runtime")
	}
	rt, err := NewRuntime(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	assertConcurrentCloseJoins(t, rt.Ctx(), rt.Promisify, rt.Close, rt.Adapter().Done())
}

func TestEngine_ConcurrentCloseJoinsNativeWorkers(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a live JavaScript engine")
	}
	engine, _ := newTerminalLifecycleEngine(t, context.Background())
	assertConcurrentCloseJoins(t, engine.Ctx(), engine.Promisify, engine.Close, engine.Adapter().Done())
}

func assertConcurrentCloseJoins(t *testing.T, ctx context.Context, promisify func(context.Context, func(context.Context) (any, error)) goeventloop.Future, closeRuntime func() error, done <-chan struct{}) {
	t.Helper()
	started := make(chan struct{})
	cancelled := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer func() {
		releaseOnce.Do(func() { close(release) })
		_ = closeRuntime()
	}()
	promisify(ctx, func(ctx context.Context) (any, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		<-release
		return nil, ctx.Err()
	})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("native worker did not start")
	}
	closed := make(chan error, 2)
	closeAndCheck := func() {
		err := closeRuntime()
		select {
		case <-done:
		default:
			err = errors.Join(err, errors.New("Close returned before terminal completion"))
		}
		closed <- err
	}
	go closeAndCheck()
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not cancel native work")
	}
	// Cancellation confirms the first Close is in progress. Its native worker
	// cannot finish until released, so a second Close must join that same work.
	go closeAndCheck()
	select {
	case err := <-closed:
		t.Fatalf("concurrent Close returned while its native worker was blocked: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	releaseOnce.Do(func() { close(release) })
	for range 2 {
		if err := terminalLifecycleResult(t, closed); err != nil {
			t.Fatal(err)
		}
	}
}
