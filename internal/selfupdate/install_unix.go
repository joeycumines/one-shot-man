//go:build !windows

package selfupdate

import "os"

// swap atomically renames staged over target. The running process keeps
// executing the old inode, and a fresh inode avoids invalidating the macOS
// code-signature cache that an in-place rewrite would trip.
func swap(staged, target string) error {
	return os.Rename(staged, target)
}
