//go:build unix

package history

import (
	"errors"
	"os"
	"syscall"
)

// lockFile takes the exclusive lock of f (flock), waiting while another
// process holds it. Closing f releases it.
func lockFile(f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
