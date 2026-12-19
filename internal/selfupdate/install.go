package selfupdate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// verifyTimeout bounds the smoke test of a staged binary.
const verifyTimeout = 30 * time.Second

// Executable returns the resolved path of the running binary. Symlinks are
// followed so that an install reached through a link (a bin directory entry,
// a version manager shim) updates the real file rather than the link.
func Executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate running executable: %w", err)
	}
	real, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", fmt.Errorf("resolve running executable %s: %w", exe, err)
	}
	return real, nil
}

// Install replaces the executable at target. write produces the new
// binary's bytes, which are staged next to target (so the final rename never
// crosses a filesystem, network mounts included), given target's permission
// bits, and checked by verify before target is touched. On any failure the
// staged file is removed and target is left as it was.
func Install(ctx context.Context, target, goos string, write func(io.Writer) error, verify func(ctx context.Context, path string) error) (err error) {
	info, err := os.Stat(target)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", target, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", target)
	}
	dir := filepath.Dir(target)
	pattern := ".osm-update-*"
	if goos == "windows" {
		pattern += ".exe"
	}
	staged, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return writeError(dir, err)
	}
	stagedPath := staged.Name()
	defer func() {
		if err == nil {
			return
		}
		if rerr := os.Remove(stagedPath); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("remove staged binary: %w", rerr))
		}
	}()
	if err := write(staged); err != nil {
		return errors.Join(err, closeError(staged.Close()))
	}
	if err := staged.Sync(); err != nil {
		return errors.Join(writeError(dir, err), closeError(staged.Close()))
	}
	if err := staged.Close(); err != nil {
		return writeError(dir, err)
	}
	if err := os.Chmod(stagedPath, info.Mode().Perm()); err != nil {
		return writeError(dir, err)
	}
	if err := verify(ctx, stagedPath); err != nil {
		return fmt.Errorf("new binary failed its check, %s left unchanged: %w", target, err)
	}
	if err := swap(stagedPath, target); err != nil {
		// Staging already proved dir writable, so a permission error here is
		// not about writing to dir (on Windows it is typically a running osm
		// holding target+".old"): swap's own message explains it.
		return err
	}
	return nil
}

// closeError annotates the result of closing the staged file after an
// earlier failure; nil stays nil so errors.Join drops it.
func closeError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("close staged binary: %w", err)
}

// writeError explains a failure to modify the install directory.
func writeError(dir string, err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("cannot modify %s, re-run as a user allowed to write there: %w", dir, err)
	}
	return fmt.Errorf("modify %s: %w", dir, err)
}

// VerifyVersion runs `<path> version` and returns the reported version
// line. It proves the staged binary executes on this host (right OS and
// architecture, not truncated, not on a noexec mount) before it replaces
// the running one. The child gets OSM_CONFIG naming a file that does not
// exist, so it starts with an empty configuration and runs none of the
// user's startup side effects (such as sync auto-pull).
func VerifyVersion(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, verifyTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "version")
	cmd.Env = append(os.Environ(), "OSM_CONFIG="+path+".config")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("run %s version: %w: %s", path, err, strings.TrimSpace(stderr.String()))
	}
	line := strings.TrimSpace(stdout.String())
	if !strings.HasPrefix(line, "osm version ") {
		return "", fmt.Errorf("run %s version: unexpected output %q", path, line)
	}
	return line, nil
}
