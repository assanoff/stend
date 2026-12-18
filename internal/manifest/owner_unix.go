//go:build unix

package manifest

import (
	"io/fs"
	"os"
	"syscall"
)

// trusted tells whether stend reads a file of .stend/ with the info fi: it
// belongs to the user stend runs as, or to root. A file another user put
// in a directory above the project, as in /tmp, would otherwise turn the
// directories below into a project, or set the image and the build
// commands of their stands. stend run as root reads them all.
func trusted(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return true
	}
	uid := os.Geteuid()
	return uid == 0 || st.Uid == 0 || int(st.Uid) == uid
}
