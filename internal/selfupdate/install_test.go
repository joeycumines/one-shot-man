package selfupdate

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// newTarget creates an installed binary stand-in holding "old".
func newTarget(t *testing.T) string {
	t.Helper()
	target := filepath.Join(t.TempDir(), BinaryName(runtime.GOOS))
	if err := os.WriteFile(target, []byte("old"), 0o750); err != nil {
		t.Fatal(err)
	}
	return target
}

// dirNames lists the entries of dir.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func writeString(s string) func(io.Writer) error {
	return func(w io.Writer) error {
		_, err := io.WriteString(w, s)
		return err
	}
}

func verifyOK(context.Context, string) error { return nil }

func TestInstallReplacesTarget(t *testing.T) {
	target := newTarget(t)
	var verified string
	err := Install(context.Background(), target, runtime.GOOS, writeString("new"), func(_ context.Context, path string) error {
		verified = path
		got, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if string(got) != "new" {
			t.Errorf("verify saw %q", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(verified) != filepath.Dir(target) {
		t.Fatalf("staged %s outside the install directory", verified)
	}
	if runtime.GOOS == "windows" && !strings.HasSuffix(verified, ".exe") {
		t.Fatalf("staged %s lacks .exe, so Windows cannot run it", verified)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Fatalf("target holds %q", got)
	}
	want := []string{filepath.Base(target)}
	if runtime.GOOS == "windows" {
		want = append(want, filepath.Base(target)+".old")
	} else {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o750 {
			t.Fatalf("mode = %v, want 0750", info.Mode().Perm())
		}
	}
	slices.Sort(want)
	if names := dirNames(t, filepath.Dir(target)); !slices.Equal(names, want) {
		t.Fatalf("install dir holds %v, want %v", names, want)
	}
}

func TestInstallFailureLeavesTarget(t *testing.T) {
	errBoom := errors.New("boom")
	for _, tc := range []struct {
		name   string
		write  func(io.Writer) error
		verify func(context.Context, string) error
	}{
		{"write fails", func(io.Writer) error { return errBoom }, verifyOK},
		{"verify fails", writeString("new"), func(context.Context, string) error { return errBoom }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := newTarget(t)
			err := Install(context.Background(), target, runtime.GOOS, tc.write, tc.verify)
			if !errors.Is(err, errBoom) {
				t.Fatalf("err = %v", err)
			}
			got, rerr := os.ReadFile(target)
			if rerr != nil {
				t.Fatal(rerr)
			}
			if string(got) != "old" {
				t.Fatalf("target holds %q", got)
			}
			if names := dirNames(t, filepath.Dir(target)); !slices.Equal(names, []string{filepath.Base(target)}) {
				t.Fatalf("install dir holds %v", names)
			}
		})
	}
}

func TestInstallRejectsNonRegularTarget(t *testing.T) {
	err := Install(context.Background(), t.TempDir(), runtime.GOOS, writeString("new"), verifyOK)
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("err = %v", err)
	}
	err = Install(context.Background(), filepath.Join(t.TempDir(), "missing"), runtime.GOOS, writeString("new"), verifyOK)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallReadOnlyDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permission bits do not restrict writes on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	target := newTarget(t)
	dir := filepath.Dir(target)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Error(err)
		}
	})
	err := Install(context.Background(), target, runtime.GOOS, writeString("new"), verifyOK)
	if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), "re-run as a user allowed to write there") {
		t.Fatalf("err = %v", err)
	}
}

// TestInstallSwapFailureReportsCause checks that a failure after staging is
// reported by swap itself. Making the install directory unwritable once the
// staged file exists forces swap's rename to fail with a permission error;
// directory-write advice cannot help there, because staging already wrote to
// that directory.
func TestInstallSwapFailureReportsCause(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permission bits do not restrict writes on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	target := newTarget(t)
	dir := filepath.Dir(target)
	err := Install(context.Background(), target, runtime.GOOS, writeString("new"), func(context.Context, string) error {
		return os.Chmod(dir, 0o555)
	})
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Error(err)
		}
	})
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("err = %v, want a permission error", err)
	}
	if strings.Contains(err.Error(), "re-run as a user allowed to write there") {
		t.Fatalf("err = %v, gives directory permission advice for a swap failure", err)
	}
}

func TestExecutableIsResolved(t *testing.T) {
	exe, err := Executable()
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		t.Fatal(err)
	}
	if resolved != exe {
		t.Fatalf("Executable() = %s, resolves further to %s", exe, resolved)
	}
}

func TestVerifyVersion(t *testing.T) {
	skipSlow(t)
	bin := filepath.Join(t.TempDir(), "helper"+filepath.Ext(BinaryName(runtime.GOOS)))
	if err := os.WriteFile(bin, testBinary(t), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(helperVersionEnv, "1.2.3")
	// The child must not inherit the user's configuration.
	t.Setenv("OSM_CONFIG", filepath.Join(t.TempDir(), "user-config"))
	line, err := VerifyVersion(context.Background(), bin)
	if err != nil {
		t.Fatal(err)
	}
	if line != "osm version 1.2.3" {
		t.Fatalf("line = %q", line)
	}
	t.Setenv(helperVersionEnv, "garbage")
	if _, err := VerifyVersion(context.Background(), bin); err == nil || !strings.Contains(err.Error(), "unexpected output") {
		t.Fatalf("err = %v", err)
	}
	notExec := filepath.Join(t.TempDir(), "junk"+filepath.Ext(BinaryName(runtime.GOOS)))
	if err := os.WriteFile(notExec, []byte("junk"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyVersion(context.Background(), notExec); err == nil {
		t.Fatal("expected a non-binary to fail verification")
	}
}
