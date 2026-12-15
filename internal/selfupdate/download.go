package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

// maxAssetBytes bounds a downloaded archive and the binary extracted from
// it. Release binaries are tens of MiB; the bound only stops runaway input.
const maxAssetBytes = 512 << 20

// maxChecksumBytes bounds a downloaded checksum sidecar.
const maxChecksumBytes = 4 << 10

// ErrChecksumMismatch reports a downloaded archive whose SHA-256 differs
// from the published checksum.
var ErrChecksumMismatch = errors.New("checksum mismatch")

// Download fetches the archive asset called name from rel into dir and
// verifies it against the published .sha256 sidecar. It returns the
// archive's path.
func (s Source) Download(ctx context.Context, rel Release, name, dir string) (string, error) {
	archive, err := rel.Asset(name)
	if err != nil {
		return "", err
	}
	sidecar, err := rel.Asset(name + checksumSuffix)
	if err != nil {
		return "", err
	}
	if archive.Size <= 0 || archive.Size > maxAssetBytes {
		return "", fmt.Errorf("asset %s reports an unusable size of %d bytes", name, archive.Size)
	}
	want, err := s.checksum(ctx, sidecar)
	if err != nil {
		return "", err
	}

	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("create download file: %w", err)
	}
	h := sha256.New()
	n, err := s.fetch(ctx, archive.URL, io.MultiWriter(f, h), maxAssetBytes)
	if cerr := f.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("write %s: %w", path, cerr)
	}
	if err != nil {
		return "", fmt.Errorf("download %s: %w", name, err)
	}
	if n != archive.Size {
		return "", fmt.Errorf("download %s: got %d bytes, release lists %d", name, n, archive.Size)
	}
	if subtle.ConstantTimeCompare(h.Sum(nil), want) != 1 {
		return "", fmt.Errorf("%w for %s: got %x, published %x", ErrChecksumMismatch, name, h.Sum(nil), want)
	}
	return path, nil
}

// checksum downloads and parses a sha256sum sidecar. It accepts the bare
// digest go-release-action writes and the "<digest>  <file>" form.
func (s Source) checksum(ctx context.Context, sidecar Asset) ([]byte, error) {
	var buf bytes.Buffer
	if _, err := s.fetch(ctx, sidecar.URL, &buf, maxChecksumBytes); err != nil {
		return nil, fmt.Errorf("download %s: %w", sidecar.Name, err)
	}
	fields := bytes.Fields(buf.Bytes())
	if len(fields) == 0 || len(fields[0]) != hex.EncodedLen(sha256.Size) {
		return nil, fmt.Errorf("%s does not hold a SHA-256 digest", sidecar.Name)
	}
	sum := make([]byte, sha256.Size)
	if _, err := hex.Decode(sum, fields[0]); err != nil {
		return nil, fmt.Errorf("%s does not hold a SHA-256 digest: %w", sidecar.Name, err)
	}
	return sum, nil
}

// fetch copies the body of a GET for rawURL into w, failing past limit
// bytes. Downloads are unauthenticated: release assets are public, and the
// token must not follow redirects to the asset storage host.
func (s Source) fetch(ctx context.Context, rawURL string, w io.Writer, limit int64) (int64, error) {
	if err := checkDownloadURL(rawURL); err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("User-Agent", s.UserAgent)
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("GET %s: %s", rawURL, resp.Status)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return n, err
	}
	if n > limit {
		return n, fmt.Errorf("GET %s: body exceeds %d bytes", rawURL, limit)
	}
	return n, nil
}
