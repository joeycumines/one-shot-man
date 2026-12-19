package selfupdate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestInstallReplacesStaleOld checks that the file a previous update moved
// aside is cleared, and the current binary takes its place.
func TestInstallReplacesStaleOld(t *testing.T) {
	target := newTarget(t)
	old := target + ".old"
	if err := os.WriteFile(old, []byte("older"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Install(context.Background(), target, "windows", writeString("new"), verifyOK); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{target: "new", old: "old"} {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Fatalf("%s holds %q, want %q", filepath.Base(path), got, want)
		}
	}
}

// TestInstallStaleOldInUse checks that an undeletable leftover fails the
// update before the running binary is touched.
func TestInstallStaleOldInUse(t *testing.T) {
	target := newTarget(t)
	old := target + ".old"
	if err := os.Mkdir(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "busy"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	err := Install(context.Background(), target, "windows", writeString("new"), verifyOK)
	if err == nil {
		t.Fatal("expected failure")
	}
	if !strings.Contains(err.Error(), "left by a previous update") {
		t.Fatalf("err = %v, want swap's explanation", err)
	}
	if msg := err.Error(); strings.Contains(msg, "modify "+filepath.Dir(target)) || strings.Contains(msg, "re-run as a user allowed to write there") {
		t.Fatalf("err = %v, wrapped in directory-permission advice", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old" {
		t.Fatalf("target holds %q", got)
	}
}
