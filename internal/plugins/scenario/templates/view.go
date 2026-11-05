package templates

import (
	"sort"
	"strconv"
	"strings"

	sc "github.com/assanoff/stend/internal/scenario"
)

// ListView is the list of bundles grouped by service (the /api/scenario page).
type ListView struct {
	Services []ServiceScenarios
}

// ServiceScenarios is a service and its scenarios.
type ServiceScenarios struct {
	Service   string
	NewURL    string
	Scenarios []ScenarioLink
}

// ScenarioLink is one scenario in the list.
type ScenarioLink struct {
	Name    string
	EditURL string
}

// EditView is the bundle editor: name/description/vars + ordered steps. RefOptions
// are the service's available .hurl tests (relative paths) for the ref step select.
type EditView struct {
	Service     string
	Path        string
	Name        string
	Description string
	Vars        string // key=value per line
	Steps       []StepView
	RefOptions  []string
}

// StepView is a step in the form: Kind (ref|hurl) + label + ref/hurl.
type StepView struct {
	Index int
	Kind  string
	Name  string
	Ref   string
	Hurl  string
}

// f returns the field name for step i: s{i}_{suffix} (parsed by scenario.parseForm).
func f(i int, suffix string) string {
	return "s" + strconv.Itoa(i) + "_" + suffix
}

// ToEditView builds the editor view from the bundle model.
func ToEditView(service, path string, s *sc.Scenario, refOptions []string) EditView {
	v := EditView{
		Service:     service,
		Path:        path,
		Name:        s.Name,
		Description: s.Description,
		Vars:        varsText(s.Vars),
		RefOptions:  refOptions,
	}
	for i, step := range s.Steps {
		sv := StepView{Index: i, Name: step.Name, Kind: "hurl", Hurl: step.Hurl}
		if step.IsRef() {
			sv.Kind, sv.Ref = "ref", step.Ref
		}
		v.Steps = append(v.Steps, sv)
	}
	return v
}

func varsText(m map[string]string) string {
	if len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(k + "=" + m[k])
	}
	return b.String()
}
