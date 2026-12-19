//go:build windows

package history

import (
	"os"

	"golang.org/x/sys/windows"
)

// lockFile takes the exclusive lock of the first byte of f (LockFileEx),
// waiting while another process holds it. Closing f releases it.
func lockFile(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, new(windows.Overlapped))
}
