package manifest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrNotFound means that neither the directory nor any directory above it
// holds .stend/stend.yaml.
var ErrNotFound = errors.New("no .stend/stend.yaml here or above")

// ErrUntrusted means that the nearest .stend/ that holds the file looked
// for belongs, or its file belongs, to another user (see trusted), and
// safeDirsVar does not name its directory.
var ErrUntrusted = errors.New("dubious ownership")

// safeDirsVar names the variable that lists the directories whose .stend/
// stend reads whoever owns it, as git's safe.directory: absolute paths
// joined by the list separator of the system (: on unix), or * for all.
const safeDirsVar = "STEND_SAFE_DIRS"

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
	return filepath.Join(p.Root, ".stend", "stend.yaml")
}

// Local returns the path of .stend/local.yaml, which may not exist.
func (p Paths) Local() string {
	return filepath.Join(p.Root, ".stend", "local.yaml")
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
// .stend/workspace.yaml at the project or above it. The nearest file of
// another user is an ErrUntrusted (see trusted).
func Find(dir string) (Paths, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Paths{}, err
	}
	if _, err := os.Stat(abs); err != nil {
		return Paths{}, err
	}
	root, err := findUp(abs, "stend.yaml")
	if err != nil {
		return Paths{}, err
	}
	if root == "" {
		return Paths{}, fmt.Errorf("%s: %w", abs, ErrNotFound)
	}
	p := Paths{Root: root}
	ws, err := findUp(root, "workspace.yaml")
	if err != nil {
		return Paths{}, err
	}
	if ws != "" {
		p.Workspace = filepath.Join(ws, ".stend", "workspace.yaml")
	}
	return p, nil
}

// findUp returns the nearest directory from dir upwards whose .stend/ holds
// the file name; "" when there is none. When the .stend/ or the file there
// belongs to another user, findUp does not pass over it, which would take
// a project for none, nor read it: it is an ErrUntrusted.
func findUp(dir, name string) (string, error) {
	for {
		ok, err := hasFile(dir, name)
		if err != nil {
			return "", err
		}
		if ok {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
}

// hasFile tells whether the .stend/ of dir holds the file name; an error
// when one of the two belongs to another user (see checkOwner).
func hasFile(dir, name string) (bool, error) {
	sd := filepath.Join(dir, ".stend")
	di, err := os.Stat(sd)
	if err != nil {
		return false, nil
	}
	file := filepath.Join(sd, name)
	fi, err := os.Stat(file)
	if err != nil || fi.IsDir() {
		return false, nil
	}
	if err := checkOwner(dir, sd, di); err != nil {
		return false, err
	}
	if err := checkOwner(dir, file, fi); err != nil {
		return false, err
	}
	return true, nil
}

// checkOwner returns an ErrUntrusted that names path, a .stend/ in dir or
// a file of it with the info fi, and its owner, when it belongs to another
// user and safeDirsVar names neither dir nor *.
func checkOwner(dir, path string, fi fs.FileInfo) error {
	if trusted(fi) || safeDir(dir) {
		return nil
	}
	return fmt.Errorf("%w: %s belongs to %s, not to you or root, and stend "+
		"reads no .stend/ of another user: chown it, or add %s to %s to "+
		"read it anyway", ErrUntrusted, path, owner(fi), dir, safeDirsVar)
}

// safeDir tells whether safeDirsVar names dir, an absolute clean path, or
// holds *.
func safeDir(dir string) bool {
	for _, d := range filepath.SplitList(os.Getenv(safeDirsVar)) {
		if d == "*" || filepath.IsAbs(d) && filepath.Clean(d) == dir {
			return true
		}
	}
	return false
}
