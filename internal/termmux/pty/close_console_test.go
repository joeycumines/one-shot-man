package pty

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestConPTY_UndrainedOutputHelper(t *testing.T) {
	ready := os.Getenv("OSM_TEST_CONPTY_UNDRAINED_READY")
	if ready == "" || testing.Short() {
		t.Skip("subprocess helper for the undrained ConPTY close test")
	}
	if _, err := os.Stdout.WriteString("output started\r\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ready, []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	chunk := []byte(strings.Repeat("undrained console output\r\n", 4096))
	for {
		if _, err := os.Stdout.Write(chunk); err != nil {
			return
		}
	}
}

func TestConPTY_CloseUndrainedOutput(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("native ConPTY close requires Windows")
	}
	if testing.Short() {
		t.Skip("starts a native ConPTY subprocess")
	}
	requireConPTYRuntime(t)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(t.TempDir(), "ready")
	ctx, cancel := context.WithTimeout(context.Background(), 2*conPTYOutputDeadline)
	defer cancel()
	proc, err := Spawn(ctx, SpawnConfig{
		Command: executable,
		Args:    []string{"-test.run=^TestConPTY_UndrainedOutputHelper$"},
		Env:     map[string]string{"OSM_TEST_CONPTY_UNDRAINED_READY": ready},
		// The helper keeps writing until its output is closed or it is killed.
		CloseGracePeriod: 100 * time.Millisecond,
		CloseForceWait:   5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	output := proc.File()
	defer func() {
		cancel()
		// If Close regresses and blocks in ClosePseudoConsole, close the
		// output pipe to release the native call before joining cleanup.
		_ = output.Close()
		_ = proc.Close()
	}()

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatal("ConPTY helper did not initialize")
		case <-ticker.C:
		}
	}
	// Intentionally never read the console output. The portable ordering test
	// verifies that its pipe is closed before signaling; this test exercises
	// that contract through the real Windows console and pipe APIs.
	closed := make(chan error, 1)
	go func() { closed <- proc.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close with undrained output: %v", err)
		}
	case <-time.After(5*time.Second + closeSchedulingSlack):
		t.Fatal("Close blocked with an undrained console output pipe")
	}
	if err := proc.Close(); err != nil {
		t.Fatalf("repeated Close changed its result: %v", err)
	}
}
