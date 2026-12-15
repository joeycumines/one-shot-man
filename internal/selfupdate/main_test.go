package selfupdate

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// helperVersionEnv turns the test binary into a stand-in osm release
// binary: run as `<binary> version` it prints "osm version <value>". The
// value "garbage" prints something that is not a version line.
const helperVersionEnv = "OSM_SELFUPDATE_HELPER_VERSION"

func TestMain(m *testing.M) {
	if v, ok := os.LookupEnv(helperVersionEnv); ok {
		if len(os.Args) != 2 || os.Args[1] != "version" {
			_, _ = fmt.Fprintf(os.Stderr, "helper: unexpected arguments %q\n", os.Args[1:])
			os.Exit(2)
		}
		if cfg := os.Getenv("OSM_CONFIG"); cfg != "" && filepath.Ext(cfg) != ".config" {
			_, _ = fmt.Fprintf(os.Stderr, "helper: inherited OSM_CONFIG %q\n", cfg)
			os.Exit(3)
		}
		if v == "garbage" {
			fmt.Println("something else")
		} else {
			fmt.Println("osm version " + v)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// testBinary returns the bytes of the running test binary, which acts as
// a release binary when helperVersionEnv is set.
func testBinary(t *testing.T) []byte {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// skipSlow skips tests that execute copied binaries in -short mode.
func skipSlow(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("slow test skipped in -short mode")
	}
}

// isolateTemp points the OS temp directory at a per-test directory, so
// code that calls os.MkdirTemp("", ...) stays inside the test's sandbox.
func isolateTemp(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(k, dir)
	}
}
