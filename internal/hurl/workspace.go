package hurl

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Service is one workspace service: a directory with a hurl test bundle
// (<Dir>/tests/*.hurl) and its configs (.env, .env.project, per-suite vars.env).
// Collection holds the suites under <Dir>/tests (same discovery as per-project).
type Service struct {
	Name       string      `json:"name"`
	Dir        string      `json:"dir"`
	Collection *Collection `json:"collection"`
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
// Services are sorted by name. Directories starting with a dot are skipped.
func DiscoverWorkspace(root string) (*Workspace, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = root
	}
	ws := &Workspace{Root: abs}

	// Single service: the root itself is a bundle (per-project mode).
	if col := discoverIfBundle(abs); col != nil {
		ws.Services = append(ws.Services, Service{Name: filepath.Base(abs), Dir: abs, Collection: col})
		return ws, nil
	}

	entries, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(abs, e.Name())
		if col := discoverIfBundle(dir); col != nil {
			ws.Services = append(ws.Services, Service{Name: e.Name(), Dir: dir, Collection: col})
		}
	}
	sort.Slice(ws.Services, func(i, j int) bool { return ws.Services[i].Name < ws.Services[j].Name })
	return ws, nil
}

// discoverIfBundle returns the Collection if <dir>/tests exists and contains
// at least one suite with *.hurl files; otherwise nil.
func discoverIfBundle(dir string) *Collection {
	fi, err := os.Stat(filepath.Join(dir, "tests"))
	if err != nil || !fi.IsDir() {
		return nil
	}
	col, err := Discover(dir)
	if err != nil || col == nil {
		return nil
	}
	for _, s := range col.Suites {
		if len(s.Files) > 0 {
			return col
		}
	}
	return nil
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
