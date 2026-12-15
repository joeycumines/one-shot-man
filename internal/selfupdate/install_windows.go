package selfupdate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// swap replaces target with staged. Windows refuses to overwrite or delete
// a running executable but allows renaming it, so target moves aside to
// target+".old" first. That file stays until the next update removes it.
func swap(staged, target string) error {
	old := target + ".old"
	if err := os.Remove(old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s left by a previous update (close any osm still running from before it): %w", old, err)
	}
	if err := os.Rename(target, old); err != nil {
		return fmt.Errorf("move %s aside: %w", target, err)
	}
	if err := os.Rename(staged, target); err != nil {
		if rerr := os.Rename(old, target); rerr != nil {
			return errors.Join(
				fmt.Errorf("install %s: %w", target, err),
				fmt.Errorf("restore %s from %s: %w", target, old, rerr),
			)
		}
		return fmt.Errorf("install %s: %w", target, err)
	}
	return nil
}
