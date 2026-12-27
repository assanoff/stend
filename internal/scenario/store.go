package scenario

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"go.yaml.in/yaml/v3"
)

// Marshal serializes the scenario to YAML (Step's omitempty fields keep it clean).
func Marshal(s *Scenario) ([]byte, error) {
	return yaml.Marshal(s)
}

// Discover finds scenarios under <root>/scenarios (*.scenario.yaml files, sorted).
func Discover(root string) ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(root, "scenarios",
		"*.scenario.yaml"))
	if err != nil {
		return nil, err
	}
	slices.Sort(matches)
	return matches, nil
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
