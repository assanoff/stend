package scenario

import (
	"os"
	"path/filepath"
	"sort"

	"gopkg.in/yaml.v3"
)

// Marshal serializes the scenario to YAML (Step's omitempty fields keep it clean).
func Marshal(s *Scenario) ([]byte, error) {
	return yaml.Marshal(s)
}

// Discover finds scenarios under <root>/scenarios (*.scenario.yaml files, sorted).
func Discover(root string) ([]string, error) {
	dir := filepath.Join(root, "scenarios")
	matches, err := filepath.Glob(filepath.Join(dir, "*.scenario.yaml"))
	if err != nil {
		return nil, err
	}
	sort.Strings(matches)
	return matches, nil
}

// Load reads and parses a scenario file.
func Load(path string) (*Scenario, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}
