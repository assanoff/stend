//go:build unix

package manifest

import (
	"io/fs"
	"os"
	"os/user"
	"strconv"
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

// owner names the owner of the file with the info fi in messages: its user
// name and uid, or the uid alone when it has no name here.
func owner(fi fs.FileInfo) string {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return "another user"
	}
	uid := strconv.FormatUint(uint64(st.Uid), 10)
	if u, err := user.LookupId(uid); err == nil {
		return u.Username + " (uid " + uid + ")"
	}
	return "uid " + uid
}
