package scenario

import (
	"path/filepath"
	"strings"
)

// FromRef builds a new bundle from one .hurl test: a single ref step.
// ref is a path relative to the service directory (e.g.
// "tests/03.order/01.idor.hurl"). The bundle is named after the file's base
// name (without .hurl).
func FromRef(ref string) *Scenario {
	name := strings.TrimSuffix(filepath.Base(ref), ".hurl")
	return &Scenario{Name: name, Steps: []Step{{Name: name, Ref: ref}}}
}
