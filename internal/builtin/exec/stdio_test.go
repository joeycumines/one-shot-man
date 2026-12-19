package exec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/term"
)

const stdioHelperEnv = "OSM_EXEC_STDIO_HELPER"

// stdioPayload holds every byte value, invalid UTF-8 and bare carriage returns
// included, and has no trailing newline.
func stdioPayload() []byte {
	payload := make([]byte, 256)
	for i := range payload {
		payload[i] = byte(i)
	}
	return payload
}

// runStdioHelper is dispatched from TestMain. "parent" spawns "child" with
// inherited stdio, so a test controls the streams by controlling the parent's.
func runStdioHelper(mode string) int {
	switch mode {
	case "foreground":
		fmt.Printf("foreground=%t\n", inForeground())
		return 0
	case "parent-quit":
		child, err := SpawnChild(context.Background(), SpawnConfig{
			Command: "sh",
			Args:    []string{"-c", "echo ready; exec sleep 30"},
			Stdio:   [3]StdioMode{StdioInherit, StdioInherit, StdioInherit},
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 90
		}
		running := ForegroundChild()
		_, _ = child.WaitContext(context.Background())
		fmt.Printf("foreground=%t running=%t after=%t signal=%s\n",
			inForeground(), running, ForegroundChild(), child.recordedSignalAtSettlement())
		return 7
	case "parent", "parent-tty":
		child, err := SpawnChild(context.Background(), SpawnConfig{
			Command: os.Args[0],
			Env:     map[string]string{stdioHelperEnv: strings.Replace(mode, "parent", "child", 1)},
			Stdio:   [3]StdioMode{StdioInherit, StdioInherit, StdioInherit},
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 90
		}
		code, _ := child.WaitContext(context.Background())
		return code
	case "child":
		if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
			return 91
		}
		_, _ = io.WriteString(os.Stderr, "err")
		return 7
	case "child-tty":
		var line [64]byte
		n, err := os.Stdin.Read(line[:])
		fmt.Printf("tty=%t,%t,%t read=%q err=%v\n", term.IsTerminal(int(os.Stdin.Fd())),
			term.IsTerminal(int(os.Stdout.Fd())), term.IsTerminal(int(os.Stderr.Fd())), line[:n], err)
		return 7
	default:
		return 92
	}
}

func TestSpawnChild_InheritedStreamsAreTransparent(t *testing.T) {
	skipSlow(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := osexec.CommandContext(ctx, os.Args[0])
	cmd.Env = append(os.Environ(), stdioHelperEnv+"=parent", "GORACE=atexit_sleep_ms=0")
	cmd.Stdin = bytes.NewReader(stdioPayload())
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err := cmd.Run()
	exitErr, ok := errors.AsType[*osexec.ExitError](err)
	if !ok || exitErr.ExitCode() != 7 {
		t.Fatalf("run = %v, want the child's exit status 7", err)
	}
	if !bytes.Equal(stdout.Bytes(), stdioPayload()) {
		t.Errorf("stdout = %q, want the stdin bytes unchanged", stdout.Bytes())
	}
	if stderr.String() != "err" {
		t.Errorf("stderr = %q, want %q", stderr.String(), "err")
	}
}

func TestSpawnChild_IgnoredStreamsEndImmediately(t *testing.T) {
	skipSlow(t)
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The helper copies stdin until EOF, so it exits only if stdin is empty.
	child, err := SpawnChild(ctx, SpawnConfig{
		Command: os.Args[0],
		Env:     map[string]string{stdioHelperEnv: "child", "GORACE": "atexit_sleep_ms=0"},
		Stdio:   [3]StdioMode{StdioIgnore, StdioIgnore, StdioPipe},
	})
	if err != nil {
		t.Fatal(err)
	}
	if data, done, err := child.ReadStdoutContext(ctx); data != "" || !done || err != nil {
		t.Errorf("ignored stdout read = (%q, %t, %v), want a clean end", data, done, err)
	}
	if data, _, err := child.ReadStderrContext(ctx); data != "err" || err != nil {
		t.Errorf("piped stderr read = (%q, %v), want %q", data, err, "err")
	}
	if err := child.WriteStdinContext(ctx, "x"); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("ignored stdin write = %v, want io.ErrClosedPipe", err)
	}
	if code, _ := child.WaitContext(ctx); code != 7 {
		t.Errorf("exit code = %d, want 7", code)
	}
}

func TestSpawn_StdioOption(t *testing.T) {
	skipSlow(t)
	_, runJS := asyncTestEnv(t)
	value, err := runJS(`
		const out = [];
		const probe = async (stdio) => {
			const child = await exec.spawn("sh", ["-c", "exit 3"], { stdio });
			const streams = [child.stdin, child.stdout, child.stderr].map((s) => s === null ? "null" : "pipe");
			out.push(streams.join() + "=" + (await child.wait()).code);
		};
		await probe(undefined);
		await probe("pipe");
		await probe("ignore");
		await probe("inherit");
		await probe(["ignore", null, "inherit"]);
		await probe(["pipe"]);
		for (const bad of ["Inherit", 1, {}, ["pipe", 2], ["pipe", "pipe", "pipe", "pipe"]]) {
			try {
				await exec.spawn("sh", ["-c", "exit 3"], { stdio: bad });
				out.push("accepted " + JSON.stringify(bad));
			} catch (e) {
				out.push(e instanceof TypeError ? "TypeError" : String(e));
			}
		}
		__collect(out.join("\n"));
	`)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"pipe,pipe,pipe=3", "pipe,pipe,pipe=3", "null,null,null=3", "null,null,null=3", "null,pipe,null=3", "pipe,pipe,pipe=3",
		"TypeError", "TypeError", "TypeError", "TypeError", "TypeError",
	}, "\n")
	if got := value.String(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// TestSpawnChild_FailedStartLeavesForeground is not parallel: the foreground
// count is shared by the process.
func TestSpawnChild_FailedStartLeavesForeground(t *testing.T) {
	_, err := SpawnChild(t.Context(), SpawnConfig{
		Command: "osm-no-such-command",
		Stdio:   [3]StdioMode{StdioInherit, StdioInherit, StdioInherit},
	})
	if err == nil {
		t.Fatal("spawning a missing command succeeded")
	}
	if ForegroundChild() {
		t.Error("a child that never started still holds the foreground")
	}
}
