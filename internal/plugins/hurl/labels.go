package hurl

import (
	"fmt"
	"strings"

	hurlcore "github.com/assanoff/stend/internal/hurl"
)

// resetLabel is the reset strategy of a suite, short, for the navigation:
// "truncate-restart ×7 · each file". The whole of it is resetTitle.
func resetLabel(s hurlcore.Suite) string {
	label := shortReset(s.Before)
	switch s.Between {
	case "", "none":
	case s.Before:
		label += " · each file"
	default:
		label += " · " + shortReset(s.Between) + " each file"
	}
	return label
}

// resetTitle is the whole reset strategy of a suite, with its tables.
func resetTitle(s hurlcore.Suite) string {
	title := "before the suite: " + fullReset(s.Before)
	if s.Between != "" && s.Between != "none" {
		title += "\nbetween files: " + fullReset(s.Between)
	}
	return title
}

// cannotReset tells what a run of suites needs that the UI cannot do, as it only
// has the querier: a reset by remigrate, which stands for an unknown one too, and
// seeds; and the command that runs them. Empty when the UI can run them.
func cannotReset(suites []hurlcore.Suite) string {
	var needs []string
	for _, s := range suites {
		var what []string
		between := len(s.Files) > 1 // a single file has nothing between
		if !hurlcore.QuerierResets(s.Before) || (between && !hurlcore.QuerierResets(s.Between)) {
			what = append(what, "remigrate")
		}
		if len(s.Seed) > 0 {
			what = append(what, "the seed "+strings.Join(s.Seed, ", "))
		}
		if len(what) > 0 {
			needs = append(needs, s.Name+" needs "+strings.Join(what, " and "))
		}
	}
	if len(needs) == 0 {
		return ""
	}
	command := "stend suite"
	if len(suites) == 1 {
		command += " --only " + suites[0].Name
	}
	return strings.Join(needs, "; ") + ", which the UI cannot apply. Run it with: " +
		command + " (--name N for a copy)"
}

// shortReset is a reset spec with the number of its tables: "truncate ×3".
func shortReset(spec string) string {
	kind, tables, ok := strings.Cut(spec, ":")
	switch {
	case spec == "" || spec == "none":
		return "no reset"
	case !ok:
		return kind
	}
	return fmt.Sprintf("%s ×%d", kind, len(splitList(tables)))
}

// fullReset is a reset spec with its tables: "truncate users, orders".
func fullReset(spec string) string {
	kind, tables, ok := strings.Cut(spec, ":")
	switch {
	case spec == "":
		return "none"
	case !ok:
		return kind
	}
	return kind + " " + strings.Join(splitList(tables), ", ")
}

// splitList splits a comma list, dropping blanks.
func splitList(s string) []string {
	var out []string
	for item := range strings.SplitSeq(s, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// matrixLabel is the matrix of a suite, short, for the navigation: "matrix ×6".
// Empty if there is no matrix.
func matrixLabel(s hurlcore.Suite) string {
	variants, _ := hurlcore.ExpandMatrix(s.Matrix)
	if len(variants) == 0 {
		return ""
	}
	return fmt.Sprintf("matrix ×%d", len(variants))
}

// matrixTitle is the matrix of a suite with its variables.
func matrixTitle(s hurlcore.Suite) string {
	variants, _ := hurlcore.ExpandMatrix(s.Matrix)
	names := make([]string, 0, len(s.Matrix))
	for _, mv := range s.Matrix {
		names = append(names, mv.Name)
	}
	return fmt.Sprintf("matrix: %d variants (%s)", len(variants), strings.Join(names, ", "))
}
