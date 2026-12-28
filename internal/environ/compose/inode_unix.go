//go:build unix

package compose

import (
	"fmt"
	"io/fs"
	"syscall"
)

// inode returns the number of the file fi on its file system, "" when it
// has none.
func inode(fi fs.FileInfo) string {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprint(st.Ino)
}
