package scenario

import (
	"fmt"
	"sort"
	"strings"
)

// Compiled is the compilation result: the concatenated .hurl plus the vars.env content.
type Compiled struct {
	Hurl string
	Vars string
}

// RefResolver returns the .hurl content for a step ref (a path relative to the
// service directory). The compiler core knows nothing about the filesystem:
// resolution happens outside (service-scoped in the UI/CLI), so the compiler
// stays pure and testable.
type RefResolver func(ref string) (string, error)

// Compile assembles the steps into ONE .hurl: steps run back to back, so hurl
// captures and variables flow between them (an e2e flow). ref → the file
// content (via resolve), hurl → the inline text as is. Vars → vars.env (keys
// are sorted to keep git diffs clean).
func Compile(s *Scenario, resolve RefResolver) (Compiled, error) {
	var b strings.Builder
	if s.Name != "" {
		fmt.Fprintf(&b, "# scenario: %s\n", s.Name)
	}
	for _, ln := range splitNonEmpty(s.Description) {
		fmt.Fprintf(&b, "# %s\n", ln)
	}
	for i, step := range s.Steps {
		body, err := stepBody(step, resolve)
		if err != nil {
			return Compiled{}, fmt.Errorf("step %d (%s): %w", i+1, stepLabel(step), err)
		}
		body = strings.TrimSpace(body)
		if body == "" {
			continue
		}
		fmt.Fprintf(&b, "\n# ===== step %d: %s =====\n", i+1, stepLabel(step))
		b.WriteString(body)
		b.WriteString("\n")
	}
	return Compiled{Hurl: b.String(), Vars: compileVars(s.Vars)}, nil
}

// stepBody returns the step's hurl body: a file (via resolve) or the inline text.
func stepBody(step Step, resolve RefResolver) (string, error) {
	if step.IsRef() {
		if resolve == nil {
			return "", fmt.Errorf("no resolver for ref %q", step.Ref)
		}
		return resolve(step.Ref)
	}
	return step.Hurl, nil
}

// stepLabel is a human-readable step label (for the separator comment).
func stepLabel(step Step) string {
	switch {
	case step.Name != "":
		return step.Name
	case step.Ref != "":
		return step.Ref
	default:
		return "inline"
	}
}

func compileVars(vars map[string]string) string {
	if len(vars) == 0 {
		return ""
	}
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=%s\n", k, vars[k])
	}
	return b.String()
}

func splitNonEmpty(s string) []string {
	var out []string
	for ln := range strings.SplitSeq(s, "\n") {
		if strings.TrimSpace(ln) != "" {
			out = append(out, ln)
		}
	}
	return out
}
