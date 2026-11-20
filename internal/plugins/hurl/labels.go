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
