// Package scenario implements scenario bundles. A scenario is an ordered SET
// of steps run BACK TO BACK as one .hurl, so captures and variables flow
// between steps (a real e2e flow). A step is either a ref to an existing .hurl
// test or inline hurl text (as a whole, not split into fields). Scenarios are
// stored as YAML (in git), compiled to .hurl and run by the shared engine
// (internal/hurl).
package scenario

import "go.yaml.in/yaml/v4"

// Scenario is a bundle: name, description, variables (config) and ordered steps.
type Scenario struct {
	Name        string            `yaml:"name"`
	Description string            `yaml:"description,omitempty"`
	Vars        map[string]string `yaml:"vars,omitempty"`
	Steps       []Step            `yaml:"steps"`
}

// Step is a bundle step: EITHER a ref to a .hurl test (Ref, a path relative to
// the service directory, always up to date) OR inline hurl text (Hurl). Name
// is a label.
type Step struct {
	Name string `yaml:"name,omitempty"`
	Ref  string `yaml:"ref,omitempty"`
	Hurl string `yaml:"hurl,omitempty"`
}

// IsRef reports whether the step refs a file (otherwise it is inline hurl).
func (s Step) IsRef() bool { return s.Ref != "" }

// Parse parses scenario YAML.
func Parse(data []byte) (*Scenario, error) {
	var s Scenario
	if err := yaml.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	return &s, nil
}
