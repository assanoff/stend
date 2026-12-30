package hurl

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Service is one workspace service: a directory with a hurl test bundle
// (<Dir>/tests/*.hurl) and its configs (.env, .env.project, per-suite vars.env).
// Collection holds the suites under <Dir>/tests (same discovery as per-project),
// and Error says what of them could not be read: those are not in Collection.
type Service struct {
	Name       string      `json:"name"`
	Dir        string      `json:"dir"`
	Collection *Collection `json:"collection"`
	Error      string      `json:"error,omitempty"`
}

// Workspace is the set of services under a root. If the root itself contains
// tests/*.hurl, it is a single service (per-project mode, when stend starts
// inside one project's directory). Otherwise the root is treated as a
// workspace: every immediate subdirectory with a test bundle is a separate
// service (e.g. ~/code/e2e → orders-api, billing-api, …).
type Workspace struct {
	Root     string    `json:"root"`
	Services []Service `json:"services"`
}

// DiscoverWorkspace finds the services under root:
//   - if <root>/tests contains suites → a single service (name = base name of root);
//   - otherwise the immediate subdirectories of root are scanned, and each one
//     whose <sub>/tests contains suites becomes a service.
//
// So does one whose tests cannot be read, with the error.
//
// Services are sorted by name. Directories starting with a dot are skipped.
func DiscoverWorkspace(root string) (*Workspace, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = root
	}
	ws := &Workspace{Root: abs}

	// Single service: the root itself is a bundle (per-project mode).
	if svc, ok := discoverService(filepath.Base(abs), abs); ok {
		ws.Services = append(ws.Services, svc)
		return ws, nil
	}

	entries, err := os.ReadDir(abs) // sorted by name
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if svc, ok := discoverService(e.Name(), filepath.Join(abs, e.Name())); ok {
			ws.Services = append(ws.Services, svc)
		}
	}
	return ws, nil
}

// discoverService returns the service in dir. ok is false when dir has no tests
// directory, which may also be one that nobody can look into, and when no suite
// there has *.hurl files.
func discoverService(name, dir string) (svc Service, ok bool) {
	fi, err := os.Stat(filepath.Join(dir, "tests"))
	if err != nil || !fi.IsDir() {
		return Service{}, false
	}
	col, err := Discover(dir)
	if col == nil {
		col = &Collection{Root: dir}
	}
	svc = Service{Name: name, Dir: dir, Collection: col}
	if err != nil {
		svc.Error = err.Error()
	}
	hasFiles := func(s Suite) bool { return len(s.Files) > 0 }
	return svc, err != nil || slices.ContainsFunc(col.Suites, hasFiles)
}

// Service returns the service with the given name (nil if there is none).
func (w *Workspace) Service(name string) *Service {
	for i := range w.Services {
		if w.Services[i].Name == name {
			return &w.Services[i]
		}
	}
	return nil
}
