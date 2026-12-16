package pty

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

// Helper programs are shared by every test that needs the same source, so the
// builds are cached by source hash and serialized: spawning one `go build` per
// test invocation turns a parallel suite into a process storm that can starve
// the children it starts. The directory outlives individual tests because a
// t.TempDir() would delete a binary another parallel test is still using; it
// is removed by TestMain.
var (
	helperProgramsMu  sync.Mutex
	helperPrograms    = map[string]string{}
	helperProgramsDir string
)

func TestMain(m *testing.M) {
	code := m.Run()
	if helperProgramsDir != "" {
		_ = os.RemoveAll(helperProgramsDir)
	}
	os.Exit(code)
}

// buildProgram compiles a Go source string into a binary and returns its path.
func buildProgram(t *testing.T, src string) string {
	t.Helper()
	if testing.Short() {
		t.Skip("spawns process to build test helper")
	}
	sum := sha256.Sum256([]byte(src))
	key := hex.EncodeToString(sum[:12])

	helperProgramsMu.Lock()
	defer helperProgramsMu.Unlock()
	if bin, ok := helperPrograms[key]; ok {
		return bin
	}
	if helperProgramsDir == "" {
		dir, err := os.MkdirTemp("", "osm-pty-testprog-")
		if err != nil {
			t.Fatalf("create helper program dir: %v", err)
		}
		helperProgramsDir = dir
	}
	sourceFile := filepath.Join(helperProgramsDir, key+".go")
	if err := os.WriteFile(sourceFile, []byte(src), 0o644); err != nil {
		t.Fatalf("write helper source: %v", err)
	}
	binName := "testprog-" + key
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	bin := filepath.Join(helperProgramsDir, binName)
	cmd := exec.Command("go", "build", "-o", bin, sourceFile)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("go build helper: %v\n%s", err, stderr.String())
	}
	helperPrograms[key] = bin
	return bin
}

// readWithin reads from p, failing the test if the read does not complete
// within timeout. A bare p.Read blocks until the child writes or the PTY
// closes, so a stalled child would hang the whole package until the test
// binary's timeout instead of failing this test with a diagnostic. The
// deferred p.Close in the caller unblocks the abandoned read.
func readWithin(t *testing.T, p *Process, timeout time.Duration) ([]byte, error) {
	t.Helper()
	type result struct {
		data []byte
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		data, err := p.Read()
		ch <- result{data: data, err: err}
	}()
	select {
	case res := <-ch:
		return res.data, res.err
	case <-time.After(timeout):
		t.Fatalf("timed out after %s waiting for PTY output", timeout)
		return nil, nil
	}
}

// buildIdleProgram builds a binary that reads stdin until EOF then exits,
// replacing "cat" in tests that need a long-lived process attached to a PTY.
func buildIdleProgram(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return "cmd.exe"
	}
	return buildProgram(t, `package main

import (
	"io"
	"os"
)

func main() {
	io.Copy(os.Stdout, os.Stdin)
}
`)
}

// buildEchoIdleProgram builds a binary that prints the given text to stdout
// and then reads stdin until EOF, replacing "sh -c 'echo text; exec cat'"
// patterns in tests.
func buildEchoIdleProgram(t *testing.T, text string) string {
	t.Helper()
	return buildProgram(t, fmt.Sprintf(`package main

import (
	"fmt"
	"io"
	"os"
)

func main() {
	fmt.Println(%q)
	io.Copy(os.Stdout, os.Stdin)
}
`, text))
}

// buildEchoProgram builds a binary that prints the given text and exits,
// replacing "sh -c 'echo text'" patterns.
func buildEchoProgram(t *testing.T, text string) string {
	t.Helper()
	return buildProgram(t, fmt.Sprintf(`package main

import "fmt"

func main() {
	fmt.Println(%q)
}
`, text))
}

// buildEnvEchoProgram builds a binary that prints the value of the given
// environment variable and exits, replacing "sh -c 'echo $VAR'" patterns.
func buildEnvEchoProgram(t *testing.T, varName string) string {
	t.Helper()
	return buildProgram(t, fmt.Sprintf(`package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Println(os.Getenv(%q))
}
`, varName))
}
