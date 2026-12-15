package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

// ExtractBinary copies the executable for goos out of the release archive
// at archivePath into w. Only a regular file at the archive root named
// BinaryName(goos) is accepted; any other entry is ignored, and a duplicate
// or non-regular entry with that name is an error.
func ExtractBinary(archivePath, goos string, w io.Writer) error {
	want := BinaryName(goos)
	switch {
	case strings.HasSuffix(archivePath, ".zip"):
		return extractZip(archivePath, want, w)
	case strings.HasSuffix(archivePath, ".tar.gz"):
		return extractTarGz(archivePath, want, w)
	default:
		return fmt.Errorf("unsupported archive format: %s", archivePath)
	}
}

// entryName normalizes an archive entry name so "./osm" and "osm" compare
// equal, while nested or escaping names never equal a bare file name.
func entryName(name string) string {
	return path.Clean(strings.ReplaceAll(name, `\`, "/"))
}

func extractTarGz(archivePath, want string, w io.Writer) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("read %s: %w", archivePath, err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	found := false
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", archivePath, err)
		}
		if entryName(hdr.Name) != want {
			continue
		}
		if found {
			return fmt.Errorf("archive %s holds more than one %s", archivePath, want)
		}
		if hdr.Typeflag != tar.TypeReg {
			return fmt.Errorf("archive entry %s is not a regular file", hdr.Name)
		}
		if err := copyBounded(w, tr, hdr.Size); err != nil {
			return fmt.Errorf("extract %s: %w", want, err)
		}
		found = true
	}
	if !found {
		return fmt.Errorf("archive %s does not contain %s", archivePath, want)
	}
	return nil
}

func extractZip(archivePath, want string, w io.Writer) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}
	defer func() { _ = zr.Close() }()
	var match *zip.File
	for _, zf := range zr.File {
		if entryName(zf.Name) != want {
			continue
		}
		if match != nil {
			return fmt.Errorf("archive %s holds more than one %s", archivePath, want)
		}
		match = zf
	}
	if match == nil {
		return fmt.Errorf("archive %s does not contain %s", archivePath, want)
	}
	if !match.Mode().IsRegular() {
		return fmt.Errorf("archive entry %s is not a regular file", match.Name)
	}
	rc, err := match.Open()
	if err != nil {
		return fmt.Errorf("extract %s: %w", want, err)
	}
	defer func() { _ = rc.Close() }()
	if err := copyBounded(w, rc, int64(match.UncompressedSize64)); err != nil {
		return fmt.Errorf("extract %s: %w", want, err)
	}
	return nil
}

// copyBounded copies exactly size bytes from r, refusing sizes beyond the
// asset bound and short or long entries.
func copyBounded(w io.Writer, r io.Reader, size int64) error {
	if size <= 0 || size > maxAssetBytes {
		return fmt.Errorf("unusable entry size %d", size)
	}
	n, err := io.Copy(w, io.LimitReader(r, size+1))
	if err != nil {
		return err
	}
	if n != size {
		return fmt.Errorf("entry declared %d bytes, read %d", size, n)
	}
	return nil
}
