package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// archiveEntry is one file in a test archive.
type archiveEntry struct {
	name     string
	body     []byte
	typeflag byte // tar only; zero means a regular file
	linkname string
}

// tarGz builds a gzip-compressed tar archive in memory.
func tarGz(t *testing.T, entries ...archiveEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0o755, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		if e.typeflag != 0 {
			hdr.Typeflag = e.typeflag
			hdr.Linkname = e.linkname
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := tw.Write(e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// zipArchive builds a zip archive in memory.
func zipArchive(t *testing.T, entries ...archiveEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// releaseArchive packs binary the way go-release-action does for goos.
func releaseArchive(t *testing.T, goos string, binary []byte) []byte {
	t.Helper()
	entries := []archiveEntry{
		{name: BinaryName(goos), body: binary},
		{name: "LICENSE", body: []byte("license")},
		{name: "README.md", body: []byte("readme")},
	}
	if goos == "windows" {
		return zipArchive(t, entries...)
	}
	return tarGz(t, entries...)
}

// fakeRelease is a TLS server mimicking the GitHub API and asset downloads
// for a single latest release.
type fakeRelease struct {
	srv *httptest.Server
	// mu guards files and authHeaders, shared with handler goroutines.
	mu sync.Mutex
	// files maps asset names to their bodies.
	files map[string][]byte
	tag   string
	// authHeaders records the Authorization header of every request by path.
	authHeaders map[string]string
}

// newFakeRelease serves tag with a correct archive and checksum for
// goos/goarch holding binary.
func newFakeRelease(t *testing.T, tag, goos, goarch string, binary []byte) *fakeRelease {
	t.Helper()
	archive := releaseArchive(t, goos, binary)
	sum := sha256.Sum256(archive)
	name := AssetName(tag, goos, goarch)
	f := &fakeRelease{
		tag: tag,
		files: map[string][]byte{
			name:                  archive,
			name + checksumSuffix: []byte(hex.EncodeToString(sum[:]) + "\n"),
		},
		authHeaders: map[string]string{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/{owner}/{repo}/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.authHeaders[r.URL.Path] = r.Header.Get("Authorization")
		type asset struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
			Size int    `json:"size"`
		}
		resp := struct {
			TagName string  `json:"tag_name"`
			Assets  []asset `json:"assets"`
		}{TagName: f.tag}
		for n, b := range f.files {
			resp.Assets = append(resp.Assets, asset{Name: n, URL: f.srv.URL + "/download/" + n, Size: len(b)})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("GET /download/{name}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.authHeaders[r.URL.Path] = r.Header.Get("Authorization")
		b, ok := f.files[r.PathValue("name")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	})
	f.srv = httptest.NewTLSServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// file returns the served body of an asset.
func (f *fakeRelease) file(name string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[name]
}

// setFile replaces a served asset, or deletes it when remove is set.
func (f *fakeRelease) setFile(name string, body []byte, remove bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if remove {
		delete(f.files, name)
		return
	}
	f.files[name] = body
}

// authHeader returns the Authorization header recorded for path.
func (f *fakeRelease) authHeader(path string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.authHeaders[path]
}

// downloadAuthHeaders returns the Authorization headers of asset downloads.
func (f *fakeRelease) downloadAuthHeaders() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for path, h := range f.authHeaders {
		if strings.HasPrefix(path, "/download/") {
			out = append(out, h)
		}
	}
	return out
}

// source returns a Source talking to the fake server.
func (f *fakeRelease) source() Source {
	return Source{HTTP: f.srv.Client(), APIBase: f.srv.URL, Repo: DefaultRepo, UserAgent: "osm/test"}
}
