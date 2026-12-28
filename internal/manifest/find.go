package manifest

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

// ErrNotFound means that neither the directory nor any directory above it
// holds .stend/stend.yaml.
var ErrNotFound = errors.New("no .stend/stend.yaml here or above")

// ErrUntrusted means that the nearest .stend/ that holds the file looked
// for belongs, or its file belongs, to another user (see trusted), outside
// a directory anyone can write to, and SafeDirsVar does not name its
// directory (see checkOwner).
var ErrUntrusted = errors.New("dubious ownership")

// SafeDirsVar names the variable that lists the directories whose .stend/
// stend reads whoever owns it, as git's safe.directory: absolute paths
// joined by the list separator of the system (: on unix), or * for all but
// those in a directory anyone can write to (see safeDir).
const SafeDirsVar = "STEND_SAFE_DIRS"

// stendDir is the directory of the files of stend in a project directory.
const stendDir = ".stend"

// Paths locate the files of one project.
type Paths struct {
	// Root is the project directory, the one that holds .stend/. Paths in
	// the manifest files are relative to it, also those of workspace.yaml.
	Root string
	// Workspace is the nearest .stend/workspace.yaml at Root or above; empty
	// when there is none.
	Workspace string
}

// Manifest returns the path of .stend/stend.yaml.
func (p Paths) Manifest() string {
	return filepath.Join(p.Root, stendDir, "stend.yaml")
}

// Local returns the path of .stend/local.yaml, which may not exist.
func (p Paths) Local() string {
	return filepath.Join(p.Root, stendDir, "local.yaml")
}

// State returns the path of .stend/state/, the files stend writes for the
// stands of the project, which stay out of git.
func (p Paths) State() string {
	return filepath.Join(p.Root, stendDir, "state")
}

// Envs returns the path of .stend/state/envs/, the state directories of
// the stands of the project.
func (p Paths) Envs() string {
	return filepath.Join(p.State(), "envs")
}

// WorkspaceFile returns the path of .stend/workspace.yaml of the directory
// dir, which may not exist.
func WorkspaceFile(dir string) string {
	return filepath.Join(dir, stendDir, "workspace.yaml")
}

// Rel returns file relative to the project directory, for messages; file
// itself when it has no such path.
func (p Paths) Rel(file string) string {
	if r, err := filepath.Rel(p.Root, file); err == nil {
		return r
	}
	return file
}

// Find returns the project of dir: the nearest directory from dir upwards
// that holds .stend/stend.yaml. It looks for the file, not for .stend/,
// because ~/.stend/ is not a project. The workspace file is the nearest
// .stend/workspace.yaml at the project or above it. A file of another user
// is passed over in /tmp and the like, and an ErrUntrusted elsewhere, unless
// STEND_SAFE_DIRS of the environment names its directory (see checkOwner).
// Without a project the error is an ErrNotFound.
func Find(dir string) (Paths, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Paths{}, err
	}
	if _, err := os.Stat(abs); err != nil {
		return Paths{}, err
	}
	root, ok, err := findUp(abs, "stend.yaml")
	if err != nil {
		return Paths{}, err
	}
	if !ok {
		return Paths{}, fmt.Errorf("%s: %w", abs, ErrNotFound)
	}
	p := Paths{Root: root}
	ws, ok, err := findUp(root, "workspace.yaml")
	if err != nil {
		return Paths{}, err
	}
	if ok {
		p.Workspace = WorkspaceFile(ws)
	}
	return p, nil
}

// findUp returns the nearest directory from dir upwards whose .stend/ holds
// the file name; ok is false when there is none. A .stend/ or file of
// another user is passed over when it lies in a directory anyone can write
// to, and an ErrUntrusted anywhere else (see checkOwner).
func findUp(dir, name string) (found string, ok bool, err error) {
	for {
		ok, err = hasFile(dir, name)
		if err != nil {
			return "", false, err
		}
		if ok {
			return dir, true, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false, nil
		}
		dir = parent
	}
}

// hasFile tells whether the .stend/ of dir holds the file name that stend
// may read. A symbolic link, as .stend/ or as the file, counts as two
// files: the link and the file it leads to, and both must pass checkOwner.
func hasFile(dir, name string) (bool, error) {
	sd := resolveLinks(filepath.Join(dir, stendDir))
	if len(sd) == 0 || !sd[len(sd)-1].fi.IsDir() {
		return false, nil
	}
	file := resolveLinks(filepath.Join(sd[len(sd)-1].path, name))
	if len(file) == 0 || file[len(file)-1].fi.IsDir() {
		return false, nil
	}
	for _, f := range append(sd, file...) {
		ok, err := checkOwner(dir, f.path, f.fi)
		if !ok || err != nil {
			return false, err
		}
	}
	return true, nil
}

// link is a file on the way to a file of .stend/, with the info of Lstat:
// the file itself, or a symbolic link that leads to it.
type link struct {
	path string
	fi   fs.FileInfo
}

// resolveLinks returns the file at path, and, when it is a symbolic link,
// the file the link leads to after it; nil when nothing is there.
func resolveLinks(path string) []link {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil
	}
	links := []link{{path, fi}}
	if fi.Mode()&fs.ModeSymlink == 0 {
		return links
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil
	}
	if fi, err = os.Lstat(target); err != nil {
		return nil
	}
	return append(links, link{target, fi})
}

// ForeignOwner tells whether the file at path, an absolute path outside
// .stend/ as the one of ./.env, belongs to another user than the one of stend
// and root, or is a symbolic link to such a file, and names that user. It is
// false for a file in a directory that SafeDirsVar names, and without a file.
func ForeignOwner(path string) (who string, foreign bool) {
	dir := filepath.Dir(path)
	for _, f := range resolveLinks(path) {
		if !trusted(f.path, f.fi) &&
			!safeDir(dir, stickyDir(filepath.Dir(f.path))) {
			return owner(f.path, f.fi), true
		}
	}
	return "", false
}

// checkOwner tells whether stend reads path, with the info fi: the .stend/
// of the project directory dir, a file of it, or the file a link of the two
// leads to. A file of the user or root is read (see trusted). One of
// another user is read when SafeDirsVar names dir. Without that it is
// passed over, with a warning, when it lies in a sticky directory anyone
// can write to, as /tmp: anyone could have put it there, and it must not
// stop the projects below. Anywhere else, as in a checkout another user
// shares, it is an ErrUntrusted.
func checkOwner(dir, path string, fi fs.FileInfo) (bool, error) {
	if trusted(path, fi) {
		return true, nil
	}
	sticky := stickyDir(filepath.Dir(path))
	if safeDir(dir, sticky) {
		return true, nil
	}
	who := owner(path, fi)
	if sticky {
		warn(path, who)
		return false, nil
	}
	return false, fmt.Errorf("%w: %s belongs to %s, not to you or root, and stend reads a .stend/ of another user only in a directory that %s lists: add %s to it if you trust the checkout, as one you share",
		ErrUntrusted, path, who, SafeDirsVar, dir)
}

// stickyDir tells whether anyone can write to dir and only the owner of a
// file there can remove it, as /tmp, /var/tmp and /dev/shm: o+w and the
// sticky bit.
func stickyDir(dir string) bool {
	fi, err := os.Stat(dir)
	if err != nil {
		return false
	}
	mode := fi.Mode()
	return mode&fs.ModeSticky != 0 && mode.Perm()&0o002 != 0
}

// safeDir tells whether SafeDirsVar names dir, an absolute clean path, or
// holds *. With exact, as for a directory in /tmp, only the path counts:
// * is not meant for a file anyone could have put there.
func safeDir(dir string, exact bool) bool {
	for _, d := range filepath.SplitList(os.Getenv(SafeDirsVar)) {
		all := d == "*" && !exact
		named := filepath.IsAbs(d) && filepath.Clean(d) == dir
		if all || named {
			return true
		}
	}
	return false
}

// warnOut takes the warnings of Find about the files it passes over; a
// variable for the tests.
var warnOut io.Writer = os.Stderr

// warned holds the files Find has warned about, to warn once a command.
var warned sync.Map

// warn tells, once a command, that Find passes over path, which belongs to
// who.
func warn(path, who string) {
	if _, ok := warned.LoadOrStore(path, true); ok {
		return
	}
	_, _ = fmt.Fprintf(warnOut, "[WARN] %s belongs to %s, not to you or root, "+
		"and anyone can write to %s: stend passes it over\n", path, who,
		filepath.Dir(path))
}
