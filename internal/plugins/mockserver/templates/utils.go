package templates

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/assanoff/stend/internal/mock"
)

// defaultMatcher is preselected when a row names no comparison.
const defaultMatcher = string(mock.DefaultOp)

// blankRows is the number of empty rows below the filled ones of an editor
// table.
const blankRows = 2

// MatcherRow is one name/matcher/value row of the editor (query parameters
// and request headers).
type MatcherRow struct {
	Name    string
	Matcher string
	Value   string
}

// HeaderRow is one name/value row of the editor (response and proxy
// headers).
type HeaderRow struct {
	Name  string
	Value string
}

// matcherRows lists the conditions by name, then the blank rows.
func matcherRows(conds mock.CondMap) []MatcherRow {
	var rows []MatcherRow
	for _, name := range slices.Sorted(maps.Keys(conds)) {
		for _, c := range conds[name] {
			rows = append(rows, MatcherRow{Name: name, Matcher: string(c.Op), Value: c.Arg})
		}
	}
	return append(rows, make([]MatcherRow, blankRows)...)
}

// headerRows lists the headers by name, a row for each value, then the blank
// rows.
func headerRows(headers mock.Headers) []HeaderRow {
	var rows []HeaderRow
	for _, name := range slices.Sorted(maps.Keys(headers)) {
		for _, value := range headers[name] {
			rows = append(rows, HeaderRow{Name: name, Value: value})
		}
	}
	return append(rows, make([]HeaderRow, blankRows)...)
}

// bodyMatcher returns the matcher and value of a condition on the whole body;
// conditions on JSON fields are not editable in the form.
func bodyMatcher(body *mock.BodyCond) (op, value string) {
	if body == nil || body.Whole == nil {
		return defaultMatcher, ""
	}
	return cmp.Or(string(body.Whole.Op), defaultMatcher), body.Whole.Arg
}

// durationText formats a positive duration; zero is blank.
func durationText(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return d.String()
}

// HistoryFilterState is the history filter form.
type HistoryFilterState struct {
	SessionID   string
	PathPattern string
	Method      string
	Status      string
	OnlyFailed  bool
	Limit       int
	ExportURL   string
}

// Filter returns the history filter the form describes.
func (s HistoryFilterState) Filter() mock.Filter {
	f := mock.Filter{
		Path:       s.PathPattern,
		Method:     s.Method,
		OnlyFailed: s.OnlyFailed,
		Limit:      s.Limit,
	}
	if n, err := strconv.Atoi(s.Status); err == nil {
		f.Status = n
	}
	return f
}
