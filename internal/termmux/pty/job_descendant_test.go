package pty

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func TestConPTY_JobDescendantHelper(t *testing.T) {
	role := os.Getenv("OSM_TEST_CONPTY_JOB_ROLE")
	if role == "" || testing.Short() {
		t.Skip("subprocess helper for ConPTY job ownership")
	}
	ready := os.Getenv("OSM_TEST_CONPTY_JOB_READY")
	if role == "descendant" {
		conn, err := net.DialTimeout("tcp", os.Getenv("OSM_TEST_CONPTY_JOB_ADDR"), 10*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := conn.Write([]byte{'R'}); err != nil {
			t.Fatal(err)
		}
		var acknowledged [1]byte
		if _, err := io.ReadFull(conn, acknowledged[:]); err != nil || acknowledged[0] != 'A' {
			t.Fatalf("parent acknowledgment: %q, %v", acknowledged, err)
		}
		if err := os.WriteFile(ready, []byte("ready"), 0600); err != nil {
			t.Fatal(err)
		}
		// The parent keeps this connection open. Only process termination can
		// close our end before the parent test tears down its own resources.
		_, _ = io.Copy(io.Discard, conn)
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := osexec.Command(executable, "-test.run=^TestConPTY_JobDescendantHelper$")
	child.Env = append(os.Environ(), "OSM_TEST_CONPTY_JOB_ROLE=descendant")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	// The parent test must not keep an extra process reference alive while
	// Job Object accounting waits for all terminated members to disappear.
	if err := child.Process.Release(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			os.Exit(17)
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("descendant did not initialize")
}

func TestConPTY_WaitTerminatesManagedDescendants(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("native ConPTY job containment requires Windows")
	}
	if testing.Short() {
		t.Skip("starts native ConPTY leader and descendant processes")
	}
	requireConPTYRuntime(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(t.TempDir(), "descendant-ready")
	ctx, cancel := context.WithTimeout(context.Background(), conPTYOutputDeadline)
	defer cancel()
	proc, err := Spawn(ctx, SpawnConfig{Command: executable,
		Args: []string{"-test.run=^TestConPTY_JobDescendantHelper$"},
		Env: map[string]string{"OSM_TEST_CONPTY_JOB_ROLE": "leader",
			"OSM_TEST_CONPTY_JOB_READY": ready, "OSM_TEST_CONPTY_JOB_ADDR": listener.Addr().String()},
		CloseForceWait: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Close()
	proc.DrainOutput(io.Discard)
	if tcp, ok := listener.(*net.TCPListener); ok {
		if err := tcp.SetDeadline(time.Now().Add(conPTYOutputDeadline)); err != nil {
			t.Fatal(err)
		}
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(conPTYOutputDeadline)); err != nil {
		t.Fatal(err)
	}
	var marker [1]byte
	if _, err := io.ReadFull(conn, marker[:]); err != nil || marker[0] != 'R' {
		t.Fatalf("descendant readiness: %q, %v", marker, err)
	}
	if _, err := conn.Write([]byte{'A'}); err != nil {
		t.Fatal(err)
	}
	code, err := proc.Wait()
	if code != 17 || err != nil {
		t.Fatalf("direct-child status and tree result: code=%d err=%v", code, err)
	}
	if err := proc.Close(); err != nil {
		t.Fatalf("confirmed job teardown failed: %v", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	// Forced process termination can close Winsock gracefully or abort its
	// connection. Both EOF and WSAECONNRESET confirm the peer has disconnected;
	// a deadline/error unrelated to disconnect must still fail the test.
	const connectionReset = syscall.Errno(10054) // WSAECONNRESET; this test executes only on Windows.
	if n, err := conn.Read(marker[:]); n != 0 || !(errors.Is(err, io.EOF) || errors.Is(err, connectionReset)) {
		t.Fatalf("Wait/Close succeeded while descendant connection remained live: n=%d err=%v", n, err)
	}
}
