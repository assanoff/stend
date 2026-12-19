//go:build unix

package history

import (
	"errors"
	"os"
	"syscall"
)

// tryLockFile takes the exclusive lock of f (flock) unless another process
// holds it, and tells whether it took it. Closing f releases it.
func tryLockFile(f *os.File) (bool, error) {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, syscall.EWOULDBLOCK):
			return false, nil
		case !errors.Is(err, syscall.EINTR):
			return false, err
		}
	}
}
