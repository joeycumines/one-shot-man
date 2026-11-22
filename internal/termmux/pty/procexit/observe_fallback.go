//go:build !windows && !linux && !darwin && !dragonfly && !freebsd && !netbsd && !openbsd

package procexit

import (
	"errors"
	"os"
)

func observeProcess(*os.Process) (bool, error) {
	return false, errors.New("pre-reap process observation is unavailable on this platform")
}
