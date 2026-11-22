package procexit

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestObserveHelper(t *testing.T) {
	if len(os.Args) > 1 && os.Args[len(os.Args)-1] == "procexit-helper" {
		os.Exit(37)
	}
}

func TestObservePreservesUnreapedStatus(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a real child")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestObserveHelper$", "--", "procexit-helper")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	for i := range 2 {
		// The second observation is certainly registered after exit. On
		// Darwin it exercises the owned-child ESRCH fast-exit case.
		observed, err := Observe(cmd.Process)
		if !observed || err != nil {
			t.Fatalf("observation %d=(%v,%v)", i, observed, err)
		}
	}
	_ = cmd.Wait()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 37 {
		t.Fatalf("observation consumed/changed status: %v", cmd.ProcessState)
	}
}

func TestObserveRejectsUnstartedProcess(t *testing.T) {
	for _, process := range []*os.Process{nil, {Pid: 0}, {Pid: -1}} {
		if observed, err := Observe(process); observed || err == nil {
			t.Fatalf("process=%v observed=%v err=%v", process, observed, err)
		}
	}
}
