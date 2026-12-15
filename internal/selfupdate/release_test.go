package selfupdate

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLatest(t *testing.T) {
	f := newFakeRelease(t, "v1.2.3", "linux", "amd64", []byte("bin"))
	rel, err := f.source().Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rel.Tag != "v1.2.3" {
		t.Fatalf("tag = %q", rel.Tag)
	}
	a, err := rel.Asset("osm-v1.2.3-linux-amd64.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	if a.Size != int64(len(f.file(a.Name))) || !strings.HasPrefix(a.URL, f.srv.URL) {
		t.Fatalf("asset = %+v", a)
	}
	if _, err := rel.Asset("osm-v1.2.3-plan9-amd64.tar.gz"); !errors.Is(err, ErrAssetMissing) {
		t.Fatalf("missing asset err = %v", err)
	}
	if got := f.authHeader("/repos/joeycumines/one-shot-man/releases/latest"); got != "" {
		t.Fatalf("unauthenticated request sent Authorization %q", got)
	}
}

func TestLatestTokenOnlyOnMetadata(t *testing.T) {
	f := newFakeRelease(t, "v1.2.3", "linux", "amd64", []byte("bin"))
	src := f.source()
	src.Token = "secret"
	rel, err := src.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := f.authHeader("/repos/joeycumines/one-shot-man/releases/latest"); got != "Bearer secret" {
		t.Fatalf("metadata Authorization = %q", got)
	}
	if _, err := src.Download(context.Background(), rel, AssetName("v1.2.3", "linux", "amd64"), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	hs := f.downloadAuthHeaders()
	if len(hs) == 0 {
		t.Fatal("no downloads recorded")
	}
	for _, h := range hs {
		if h != "" {
			t.Fatalf("download sent Authorization %q", h)
		}
	}
}

func TestLatestErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		is      error
		contain string
	}{
		{
			name:    "no release",
			handler: func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) },
			is:      ErrNoRelease,
		},
		{
			name: "rate limited 403",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("X-RateLimit-Reset", "1700000000")
				w.WriteHeader(http.StatusForbidden)
			},
			is:      ErrRateLimited,
			contain: "GH_TOKEN",
		},
		{
			name: "rate limited 429",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "60")
				w.WriteHeader(http.StatusTooManyRequests)
			},
			is:      ErrRateLimited,
			contain: "60 seconds",
		},
		{
			name: "forbidden",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "nope", http.StatusForbidden)
			},
			contain: "403 Forbidden: nope",
		},
		{
			name:    "bad json",
			handler: func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("{")) },
			contain: "decode latest release",
		},
		{
			name: "unsafe tag",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"tag_name":"../v1","assets":[]}`))
			},
			contain: "unusable tag",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(tc.handler)
			defer srv.Close()
			src := Source{HTTP: srv.Client(), APIBase: srv.URL, Repo: DefaultRepo, UserAgent: "osm/test"}
			_, err := src.Latest(context.Background())
			if err == nil {
				t.Fatal("expected error")
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Fatalf("err = %v, want %v", err, tc.is)
			}
			if !strings.Contains(err.Error(), tc.contain) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.contain)
			}
		})
	}
}
