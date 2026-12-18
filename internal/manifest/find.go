package manifest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrNotFound means that neither the directory nor any directory above it
// holds .stend/stend.yaml.
var ErrNotFound = errors.New("no .stend/stend.yaml here or above")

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
// .stend/workspace.yaml at the project or above it. Files of another user
// are passed over (see trusted).
func Find(dir string) (Paths, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Paths{}, err
	}
	if _, err := os.Stat(abs); err != nil {
		return Paths{}, err
	}
	root, ok := findUp(abs, "stend.yaml")
	if !ok {
		return Paths{}, fmt.Errorf("%s: %w", abs, ErrNotFound)
	}
	p := Paths{Root: root}
	if ws, ok := findUp(root, "workspace.yaml"); ok {
		p.Workspace = filepath.Join(ws, ".stend", "workspace.yaml")
	}
	return p, nil
}

// findUp returns the nearest directory from dir upwards whose .stend/ holds
// the file name, and both belong to the user or to root (see trusted).
func findUp(dir, name string) (string, bool) {
	for {
		if owned(filepath.Join(dir, ".stend"), name) {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// owned tells whether the directory dir holds the file name and both are
// trusted.
func owned(dir, name string) bool {
	di, err := os.Stat(dir)
	if err != nil || !trusted(di) {
		return false
	}
	fi, err := os.Stat(filepath.Join(dir, name))
	return err == nil && !fi.IsDir() && trusted(fi)
}
