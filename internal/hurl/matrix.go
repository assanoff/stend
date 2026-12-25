package hurl

import (
	"cmp"
	"strings"
)

// MaxMatrixVariants caps the number of matrix combinations to guard against
// an explosion of runs: 3×3×3 = 27 is fine, 10×10 = 100 gets truncated. Extra
// combinations are dropped (ExpandMatrix returns dropped), and the caller must
// tell the user ("no silent caps").
const MaxMatrixVariants = 64

// Variant is one matrix combination: name=value pairs injected as --variable
// (ExtraVars, on top of vars.env) plus a human-readable label for the UI/log.
type Variant struct {
	Label string   // "locale=en, channel=push"
	Vars  []string // ["locale=en", "channel=push"] → Options.ExtraVars
}

// ExpandMatrix expands the matrix variables into the Cartesian product of
// variants in a deterministic order (the first variable changes slowest).
// Returns at most MaxMatrixVariants variants and the number of dropped
// combinations. An empty matrix → (nil, 0): the caller treats it as "one
// regular run without overlays".
func ExpandMatrix(matrix []MatrixVar) (variants []Variant, dropped int) {
	// drop variables without values
	vars := make([]MatrixVar, 0, len(matrix))
	for _, mv := range matrix {
		if mv.Name != "" && len(mv.Values) > 0 {
			vars = append(vars, mv)
		}
	}
	if len(vars) == 0 {
		return nil, 0
	}

	total := 1
	for _, mv := range vars {
		total *= len(mv.Values)
	}

	// start with one empty variant and "multiply" it by each variable in turn
	// (the first variable is the outermost loop, so it changes slowest).
	acc := []Variant{{}}
	for _, mv := range vars {
		next := make([]Variant, 0, len(acc)*len(mv.Values))
		for _, base := range acc {
			for _, val := range mv.Values {
				kv := mv.Name + "=" + val
				label := kv
				if base.Label != "" {
					label = base.Label + ", " + kv
				}
				vs := make([]string, len(base.Vars), len(base.Vars)+1)
				copy(vs, base.Vars)
				vs = append(vs, kv)
				next = append(next, Variant{Label: label, Vars: vs})
			}
		}
		acc = next
		if len(acc) > MaxMatrixVariants {
			acc = acc[:MaxMatrixVariants]
			return acc, total - MaxMatrixVariants
		}
	}
	return acc, 0
}

// FilterMatrix splits the matrix into hurl variables and app env: keys listed
// in exclude (application env) go to the second list. The UI handles only hurl
// variables (it can't restart the container), so it doesn't expand app-env keys
// and shows a warning instead; such variants run only from the CLI.
func FilterMatrix(matrix []MatrixVar, exclude []string) (hurlVars, appEnv []MatrixVar) {
	ex := make(map[string]bool, len(exclude))
	for _, k := range exclude {
		ex[k] = true
	}
	for _, mv := range matrix {
		if ex[mv.Name] {
			appEnv = append(appEnv, mv)
		} else {
			hurlVars = append(hurlVars, mv)
		}
	}
	return hurlVars, appEnv
}

// MatrixSummary is a short text summary of the matrix for the UI/log, e.g.
// "locale ∈ {en, de}; channel ∈ {push, sms}", an empty value as "". Without
// a matrix it is empty.
func MatrixSummary(matrix []MatrixVar) string {
	parts := make([]string, 0, len(matrix))
	for _, mv := range matrix {
		if mv.Name == "" || len(mv.Values) == 0 {
			continue
		}
		values := make([]string, len(mv.Values))
		for i, v := range mv.Values {
			values[i] = cmp.Or(v, emptyValue)
		}
		parts = append(parts, mv.Name+" ∈ {"+strings.Join(values, ", ")+"}")
	}
	return strings.Join(parts, "; ")
}
