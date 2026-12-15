package selfupdate

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeArchive stores body under name in a fresh temp dir.
func writeArchive(t *testing.T, name string, body []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExtractBinary(t *testing.T) {
	bin := []byte("the binary")
	for _, tc := range []struct {
		name    string
		goos    string
		file    string
		archive func(t *testing.T) []byte
		contain string // empty means success
	}{
		{
			name: "release tar.gz", goos: "linux", file: "a.tar.gz",
			archive: func(t *testing.T) []byte { return releaseArchive(t, "linux", bin) },
		},
		{
			name: "release zip", goos: "windows", file: "a.zip",
			archive: func(t *testing.T) []byte { return releaseArchive(t, "windows", bin) },
		},
		{
			name: "dot-slash entry", goos: "darwin", file: "a.tar.gz",
			archive: func(t *testing.T) []byte { return tarGz(t, archiveEntry{name: "./osm", body: bin}) },
		},
		{
			name: "nested only", goos: "linux", file: "a.tar.gz",
			archive: func(t *testing.T) []byte { return tarGz(t, archiveEntry{name: "dist/osm", body: bin}) },
			contain: "does not contain osm",
		},
		{
			name: "traversal only", goos: "windows", file: "a.zip",
			archive: func(t *testing.T) []byte { return zipArchive(t, archiveEntry{name: "../osm.exe", body: bin}) },
			contain: "does not contain osm.exe",
		},
		{
			name: "symlink", goos: "linux", file: "a.tar.gz",
			archive: func(t *testing.T) []byte {
				return tarGz(t, archiveEntry{name: "osm", typeflag: tar.TypeSymlink, linkname: "/bin/sh"})
			},
			contain: "not a regular file",
		},
		{
			name: "duplicate tar", goos: "linux", file: "a.tar.gz",
			archive: func(t *testing.T) []byte {
				return tarGz(t, archiveEntry{name: "osm", body: bin}, archiveEntry{name: "./osm", body: []byte("evil")})
			},
			contain: "more than one",
		},
		{
			name: "duplicate zip", goos: "windows", file: "a.zip",
			archive: func(t *testing.T) []byte {
				return zipArchive(t, archiveEntry{name: "osm.exe", body: bin}, archiveEntry{name: "osm.exe", body: []byte("evil")})
			},
			contain: "more than one",
		},
		{
			name: "empty binary", goos: "linux", file: "a.tar.gz",
			archive: func(t *testing.T) []byte { return tarGz(t, archiveEntry{name: "osm"}) },
			contain: "unusable entry size",
		},
		{
			name: "wrong platform name", goos: "windows", file: "a.zip",
			archive: func(t *testing.T) []byte { return zipArchive(t, archiveEntry{name: "osm", body: bin}) },
			contain: "does not contain osm.exe",
		},
		{
			name: "corrupt gzip", goos: "linux", file: "a.tar.gz",
			archive: func(t *testing.T) []byte { return []byte("not gzip") },
			contain: "gzip",
		},
		{
			name: "unknown format", goos: "linux", file: "a.tar.xz",
			archive: func(t *testing.T) []byte { return []byte("x") },
			contain: "unsupported archive format",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeArchive(t, tc.file, tc.archive(t))
			var out bytes.Buffer
			err := ExtractBinary(path, tc.goos, &out)
			if tc.contain == "" {
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(out.Bytes(), bin) {
					t.Fatalf("extracted %q", out.Bytes())
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.contain) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.contain)
			}
		})
	}
}
