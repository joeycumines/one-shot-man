package bt

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	goeventloop "github.com/joeycumines/go-eventloop"
	"github.com/joeycumines/goja"
	gojaeventloop "github.com/joeycumines/goja-eventloop"
	"github.com/joeycumines/goja_nodejs/require"
)

func TestBridgeParentCancellationClosesAdmissionBeforeStopCallback(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a JavaScript event loop")
	}
	loop, err := goeventloop.New()
	if err != nil {
		t.Fatal(err)
	}
	vm := goja.New()
	registry := require.NewRegistry()
	registry.Enable(vm)
	adapter, err := gojaeventloop.New(loop, vm)
	if err != nil {
		t.Fatal(err)
	}
	if err := adapter.Bind(); err != nil {
		t.Fatal(err)
	}
	loopCtx, stopLoop := context.WithCancel(context.Background())
	go loop.Run(loopCtx)
	parent, cancelParent := context.WithCancel(context.Background())
	bridge := NewBridge(parent, loop, vm, registry, adapter)
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(func() {
		unblock()
		cancelParent()
		bridge.Stop()
		stopLoop()
		// stopLoop cancels the loop's run context, so the loop may already
		// have reached terminal completion by the time Shutdown runs; in that
		// state Shutdown reports ErrLoopTerminated, which is success for a
		// teardown that only wants to be sure the loop is gone.
		if err := loop.Shutdown(context.Background()); err != nil && !errors.Is(err, goeventloop.ErrLoopTerminated) {
			t.Error(err)
		}
	})

	// Hold the asynchronous Stop notification back. This forces the interval
	// after parent cancellation but before its AfterFunc has run, without a
	// scheduler-dependent sleep or changing the real context's Err/Done.
	bridge.mu.Lock()
	stopNotification := bridge.stopParentCtx
	bridge.mu.Unlock()
	if stopNotification == nil || !stopNotification() {
		t.Fatal("could not hold back the parent cancellation notification")
	}

	var calls atomic.Int32
	inlineResults := make(chan [2]error, 1)
	if err := loop.Submit(func() {
		close(entered)
		<-release
		callback := func(*goja.Runtime) error { calls.Add(1); return nil }
		inlineResults <- [2]error{
			bridge.RunSync(context.Background(), callback),
			bridge.TryRunSync(context.Background(), vm, callback),
		}
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not enter the admission barrier")
	}
	if !bridge.Run(func(*goja.Runtime) { calls.Add(1) }) {
		t.Fatal("callback was not admitted before cancellation")
	}
	cancelParent()
	if bridge.Run(func(*goja.Runtime) { calls.Add(1) }) {
		t.Error("Run admitted a callback after parent cancellation")
	}
	finished := make(chan struct{})
	if err := loop.Submit(func() { close(finished) }); err != nil {
		t.Fatal(err)
	}
	unblock()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not drain the callback barrier")
	}
	for _, err := range <-inlineResults {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("inline execution = %v, want parent cancellation", err)
		}
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("%d callbacks executed between parent cancellation and Stop", got)
	}
}
