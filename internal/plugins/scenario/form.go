package scenario

import (
	"strconv"
	"strings"

	"github.com/assanoff/stend/internal/plugins/scenario/templates"
	sc "github.com/assanoff/stend/internal/scenario"
)

// formData is the parsed bundle editor form. Steps are kept at the view level
// (with an explicit Kind), so a round trip keeps the kind even of empty steps (just
// added ones). It is converted to the sc.Scenario model on save/preview/run.
type formData struct {
	Service     string
	Path        string
	Name        string
	Description string
	Vars        string
	Steps       []templates.StepView
}

// parseForm parses the form. Steps are numbered s{i}_*; the first missing kind ends them.
func parseForm(get func(string) string) formData {
	fd := formData{
		Service:     get("service"),
		Path:        get("path"),
		Name:        strings.TrimSpace(get("name")),
		Description: strings.TrimSpace(get("description")),
		Vars:        get("vars"),
	}
	for i := 0; ; i++ {
		p := "s" + strconv.Itoa(i) + "_"
		kind := strings.TrimSpace(get(p + "kind"))
		if kind == "" {
			break
		}
		fd.Steps = append(fd.Steps, templates.StepView{
			Index: i,
			Kind:  kind,
			Name:  strings.TrimSpace(get(p + "name")),
			Ref:   strings.TrimSpace(get(p + "ref")),
			Hurl:  get(p + "hurl"),
		})
	}
	return fd
}

// reindex reassigns Index 0..n-1 (after add/remove/reorder the form fields must
// form a contiguous range).
func reindex(steps []templates.StepView) {
	for i := range steps {
		steps[i].Index = i
	}
}

// toScenario converts the form into the model, dropping completely empty steps.
func (fd formData) toScenario() *sc.Scenario {
	s := &sc.Scenario{Name: fd.Name, Description: fd.Description, Vars: parseVars(fd.Vars)}
	for _, sv := range fd.Steps {
		st := sc.Step{Name: sv.Name}
		if sv.Kind == "ref" {
			st.Ref = sv.Ref
		} else {
			st.Hurl = sv.Hurl
		}
		if st.Ref == "" && strings.TrimSpace(st.Hurl) == "" && st.Name == "" {
			continue
		}
		s.Steps = append(s.Steps, st)
	}
	return s
}

// parseVars returns the variables of the key=value lines of s, nil when there
// are none. Blank lines, # comments and lines without = are skipped.
func parseVars(s string) map[string]string {
	out := map[string]string{}
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
