//go:build unix

package projectfile

import (
	"io/fs"
	"os"
	"syscall"
)

// copyOwner gives the file at path the user and the group of like.
func copyOwner(path string, like fs.FileInfo) error {
	st, ok := like.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	return os.Chown(path, int(st.Uid), int(st.Gid))
}
