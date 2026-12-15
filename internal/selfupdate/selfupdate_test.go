package selfupdate

import (
	"bytes"
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
)

// TestUpdaterRun drives the whole flow against a fake release whose binary
// is the test binary, then runs the installed result.
func TestUpdaterRun(t *testing.T) {
	isolateTemp(t)
	skipSlow(t)
	bin := testBinary(t)
	f := newFakeRelease(t, "v9.9.9", runtime.GOOS, runtime.GOARCH, bin)
	target := newTarget(t)
	t.Setenv(helperVersionEnv, "9.9.9")
	res, err := Updater{
		Source: f.source(),
		Target: target,
		GOOS:   runtime.GOOS,
		GOARCH: runtime.GOARCH,
		Verify: VerifyVersion,
	}.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Tag != "v9.9.9" || res.Version != "osm version 9.9.9" {
		t.Fatalf("result = %+v", res)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, bin) {
		t.Fatal("installed binary differs from the release binary")
	}
	if line, err := VerifyVersion(context.Background(), target); err != nil || line != "osm version 9.9.9" {
		t.Fatalf("installed binary: %q, %v", line, err)
	}
}

func TestUpdaterRunNoPlatformBuild(t *testing.T) {
	isolateTemp(t)
	f := newFakeRelease(t, "v9.9.9", "linux", "amd64", []byte("bin"))
	target := newTarget(t)
	_, err := Updater{
		Source: f.source(),
		Target: target,
		GOOS:   "plan9",
		GOARCH: "arm",
		Verify: func(context.Context, string) (string, error) {
			t.Error("verify must not run")
			return "", nil
		},
	}.Run(context.Background())
	if !errors.Is(err, ErrAssetMissing) || !strings.Contains(err.Error(), "no build for plan9/arm") {
		t.Fatalf("err = %v", err)
	}
}

func TestUpdaterRunChecksumFailureLeavesTarget(t *testing.T) {
	isolateTemp(t)
	f := newFakeRelease(t, "v9.9.9", "linux", "amd64", []byte("bin"))
	name := AssetName("v9.9.9", "linux", "amd64")
	f.setFile(name+checksumSuffix, []byte(strings.Repeat("ab", 32)), false)
	target := newTarget(t)
	_, err := Updater{
		Source: f.source(),
		Target: target,
		GOOS:   "linux",
		GOARCH: "amd64",
		Verify: func(context.Context, string) (string, error) { return "osm version x", nil },
	}.Run(context.Background())
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("err = %v", err)
	}
	got, rerr := os.ReadFile(target)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if string(got) != "old" {
		t.Fatalf("target holds %q", got)
	}
}
