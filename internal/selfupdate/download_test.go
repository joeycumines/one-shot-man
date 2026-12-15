package selfupdate

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestDownloadVerifiesChecksum(t *testing.T) {
	const tag = "v1.2.3"
	name := AssetName(tag, "linux", "amd64")
	for _, tc := range []struct {
		name    string
		mutate  func(f *fakeRelease)
		is      error
		contain string
	}{
		{name: "ok"},
		{
			name: "digest with filename",
			mutate: func(f *fakeRelease) {
				f.setFile(name+checksumSuffix, []byte(strings.TrimSpace(string(f.file(name+checksumSuffix)))+"  "+name+"\n"), false)
			},
		},
		{
			name: "mismatch",
			mutate: func(f *fakeRelease) {
				f.setFile(name+checksumSuffix, []byte(strings.Repeat("0", 64)), false)
			},
			is: ErrChecksumMismatch,
		},
		{
			name:    "malformed sidecar",
			mutate:  func(f *fakeRelease) { f.setFile(name+checksumSuffix, []byte("not-a-digest"), false) },
			contain: "does not hold a SHA-256 digest",
		},
		{
			name:    "empty sidecar",
			mutate:  func(f *fakeRelease) { f.setFile(name+checksumSuffix, nil, false) },
			contain: "does not hold a SHA-256 digest",
		},
		{
			name:   "missing sidecar",
			mutate: func(f *fakeRelease) { f.setFile(name+checksumSuffix, nil, true) },
			is:     ErrAssetMissing,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeRelease(t, tag, "linux", "amd64", []byte("binary"))
			if tc.mutate != nil {
				tc.mutate(f)
			}
			src := f.source()
			rel, err := src.Latest(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			path, err := src.Download(context.Background(), rel, name, t.TempDir())
			if tc.is == nil && tc.contain == "" {
				if err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != string(f.file(name)) {
					t.Fatal("downloaded archive differs from served archive")
				}
				return
			}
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

func TestDownloadRejectsInconsistentAssets(t *testing.T) {
	const tag = "v1.2.3"
	name := AssetName(tag, "linux", "amd64")
	f := newFakeRelease(t, tag, "linux", "amd64", []byte("binary"))
	src := f.source()
	rel, err := src.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	withAsset := func(mut func(a *Asset)) Release {
		out := Release{Tag: rel.Tag}
		for _, a := range rel.Assets {
			if a.Name == name {
				mut(&a)
			}
			out.Assets = append(out.Assets, a)
		}
		return out
	}
	for _, tc := range []struct {
		name    string
		rel     Release
		contain string
	}{
		{"size mismatch", withAsset(func(a *Asset) { a.Size++ }), "release lists"},
		{"zero size", withAsset(func(a *Asset) { a.Size = 0 }), "unusable size"},
		{"oversize", withAsset(func(a *Asset) { a.Size = maxAssetBytes + 1 }), "unusable size"},
		{"plain http", withAsset(func(a *Asset) { a.URL = "http" + strings.TrimPrefix(a.URL, "https") }), "not an absolute https URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := src.Download(context.Background(), tc.rel, name, t.TempDir())
			if err == nil || !strings.Contains(err.Error(), tc.contain) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.contain)
			}
		})
	}
}
