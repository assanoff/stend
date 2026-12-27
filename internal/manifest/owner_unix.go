//go:build unix

package manifest

import (
	"io/fs"
	"os"
	"os/user"
	"strconv"
	"syscall"
)

// ownerUID returns the uid of the owner of the file at path with the info
// fi; ok is false when the info holds none. A variable for the tests, which
// give a file another owner.
var ownerUID = func(_ string, fi fs.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}

// trusted tells whether stend reads the file at path, a file of .stend/
// with the info fi: it belongs to the user stend runs as, or to root. A
// file another user put in a directory above the project, as in /tmp,
// would otherwise turn the directories below into a project, or set the
// image and the build commands of their stands. stend run as root reads
// them all. A file whose info holds no uid has no owner to refuse and is
// read, as every file is where there are no owners (see owner_other.go);
// the info of os.Lstat always holds one here.
func trusted(path string, fi fs.FileInfo) bool {
	uid, ok := ownerUID(path, fi)
	if !ok {
		return true
	}
	me := os.Geteuid()
	return me == 0 || uid == 0 || int(uid) == me
}

// owner names the owner of the file at path with the info fi in messages:
// its user name and uid, or the uid alone when it has no name here.
func owner(path string, fi fs.FileInfo) string {
	id, ok := ownerUID(path, fi)
	if !ok {
		return "another user"
	}
	uid := strconv.FormatUint(uint64(id), 10)
	if u, err := user.LookupId(uid); err == nil {
		return u.Username + " (uid " + uid + ")"
	}
	return "uid " + uid
}
