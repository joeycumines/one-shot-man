package command

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/joeycumines/one-shot-man/internal/selfupdate"
)

// updateArchive packs body as the platform's osm binary, as the release
// workflow does.
func updateArchive(t *testing.T, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	name := selfupdate.BinaryName(runtime.GOOS)
	if runtime.GOOS == "windows" {
		zw := zip.NewWriter(&buf)
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// newUpdateServer serves a latest release v2.0.0 holding binary for this
// platform; withRelease false makes the latest-release lookup 404.
func newUpdateServer(t *testing.T, binary []byte, withRelease bool) *httptest.Server {
	t.Helper()
	const tag = "v2.0.0"
	archive := updateArchive(t, binary)
	sum := sha256.Sum256(archive)
	name := selfupdate.AssetName(tag, runtime.GOOS, runtime.GOARCH)
	files := map[string][]byte{name: archive, name + ".sha256": []byte(hex.EncodeToString(sum[:]))}
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/{owner}/{repo}/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		if !withRelease {
			http.NotFound(w, r)
			return
		}
		type asset struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
			Size int    `json:"size"`
		}
		var assets []asset
		for n, b := range files {
			assets = append(assets, asset{Name: n, URL: srv.URL + "/dl/" + n, Size: len(b)})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": tag, "assets": assets})
	})
	mux.HandleFunc("GET /dl/{name}", func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[r.PathValue("name")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	})
	srv = httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// fakeUpdater points c at srv and a scratch target holding "old". The OS
// temp directory is redirected so the download stays inside the test.
func fakeUpdater(t *testing.T, c *UpdateCommand, srv *httptest.Server) string {
	t.Helper()
	tmp := t.TempDir()
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(k, tmp)
	}
	target := filepath.Join(t.TempDir(), selfupdate.BinaryName(runtime.GOOS))
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	c.updater = func() (selfupdate.Updater, error) {
		return selfupdate.Updater{
			Source: selfupdate.Source{HTTP: srv.Client(), APIBase: srv.URL, Repo: selfupdate.DefaultRepo, UserAgent: "osm/test"},
			Target: target,
			GOOS:   runtime.GOOS,
			GOARCH: runtime.GOARCH,
			Verify: func(_ context.Context, path string) (string, error) {
				b, err := os.ReadFile(path)
				if err != nil {
					return "", err
				}
				return "osm version " + string(b), nil
			},
		}, nil
	}
	return target
}

func TestUpdateCommandInstallsLatest(t *testing.T) {
	c := NewUpdateCommand("1.0.0")
	target := fakeUpdater(t, c, newUpdateServer(t, []byte("2.0.0"), true))
	var stdout, stderr bytes.Buffer
	if err := c.Execute(nil, &stdout, &stderr); err != nil {
		t.Fatalf("Execute: %v (stderr %q)", err, stderr.String())
	}
	if got, want := stdout.String(), "Installed v2.0.0: osm version 2.0.0\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	if !strings.Contains(stderr.String(), "Updating osm 1.0.0 at "+target) {
		t.Fatalf("stderr = %q", stderr.String())
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "2.0.0" {
		t.Fatalf("target holds %q", got)
	}
}

func TestUpdateCommandNoRelease(t *testing.T) {
	c := NewUpdateCommand("1.0.0")
	target := fakeUpdater(t, c, newUpdateServer(t, []byte("2.0.0"), false))
	var stdout, stderr bytes.Buffer
	err := c.Execute(nil, &stdout, &stderr)
	if !errors.Is(err, selfupdate.ErrNoRelease) || !strings.HasPrefix(err.Error(), "update failed: ") {
		t.Fatalf("err = %v", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q", stdout.String())
	}
	got, rerr := os.ReadFile(target)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if string(got) != "old" {
		t.Fatalf("target holds %q", got)
	}
}

func TestUpdateCommandRejectsArguments(t *testing.T) {
	c := NewUpdateCommand("1.0.0")
	c.updater = func() (selfupdate.Updater, error) {
		t.Fatal("updater must not be built")
		return selfupdate.Updater{}, nil
	}
	var stdout, stderr bytes.Buffer
	err := c.Execute([]string{"v1.0.0"}, &stdout, &stderr)
	if !errors.Is(err, ErrUnexpectedArguments) || !IsSilent(err) {
		t.Fatalf("err = %v", err)
	}
}
