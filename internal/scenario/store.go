package scenario

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v4"
)

// Marshal serializes the scenario to YAML (Step's omitempty fields keep it
// clean). Texts lose the blanks they start with, which mean nothing in them: the
// yaml package writes such a text as a block that it cannot read back.
func Marshal(s *Scenario) ([]byte, error) {
	c := *s
	c.Description = trimStart(s.Description)
	c.Steps = slices.Clone(s.Steps)
	for i := range c.Steps {
		c.Steps[i].Hurl = trimStart(c.Steps[i].Hurl)
	}
	return yaml.Marshal(&c)
}

func trimStart(text string) string {
	return strings.TrimLeftFunc(text, unicode.IsSpace)
}

// Discover finds scenarios under <root>/scenarios (*.scenario.yaml files, sorted).
func Discover(root string) ([]string, error) {
	dir := filepath.Join(root, "scenarios")
	entries, err := os.ReadDir(dir) // sorted by name
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".scenario.yaml") {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	return files, nil
}

// Load reads and parses a scenario file.
func Load(path string) (*Scenario, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("parse the scenario %s: %w", path, err)
	}
	return s, nil
}

// ErrRef is the error of a step ref that is not one of the tests of the
// service.
var ErrRef = errors.New("a ref is a .hurl file inside tests/")

// DirResolver returns the resolver of the refs of the service in serviceDir. It
// reads the .hurl files inside serviceDir/tests and nothing else: any other ref
// is ErrRef, also one that leaves the directory through a symbolic link.
func DirResolver(serviceDir string) RefResolver {
	return func(ref string) (string, error) {
		name, ok := strings.CutPrefix(filepath.ToSlash(filepath.Clean(ref)), "tests/")
		if !ok || !strings.HasSuffix(name, ".hurl") {
			return "", fmt.Errorf("ref %q: %w", ref, ErrRef)
		}
		root, err := os.OpenRoot(filepath.Join(serviceDir, "tests"))
		if err != nil {
			return "", fmt.Errorf("read ref %q: %w", ref, err)
		}
		defer func() { _ = root.Close() }()
		data, err := root.ReadFile(name)
		switch {
		case err == nil:
			return string(data), nil
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, fs.ErrPermission):
			return "", fmt.Errorf("read ref %q: %w", ref, err)
		default: // a link that leads out, which has no error of its own, or no file
			return "", fmt.Errorf("ref %q: %w: %w", ref, ErrRef, err)
		}
	}
}
