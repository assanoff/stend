package templates

import (
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/assanoff/stend/internal/mock"
)

// MatcherOptions are the comparisons offered by the mock editor.
var MatcherOptions = func() []string {
	ops := mock.Ops()
	names := make([]string, len(ops))
	for i, op := range ops {
		names[i] = string(op)
	}
	return names
}()

// defaultMatcher is preselected when a row names no comparison.
const defaultMatcher = string(mock.DefaultOp)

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

// DetermineResponseMode names the editor tab of the stub's answer.
func DetermineResponseMode(st *mock.Stub) string {
	if st == nil {
		return "static"
	}
	return st.Kind()
}

// BuildMatcherRows lists the conditions by name, then extra blank rows.
func BuildMatcherRows(conds mock.CondMap, extra int) []MatcherRow {
	rows := make([]MatcherRow, 0)
	for _, name := range slices.Sorted(maps.Keys(conds)) {
		for _, c := range conds[name] {
			rows = append(rows, MatcherRow{Name: name, Matcher: string(c.Op), Value: c.Arg})
		}
	}
	return append(rows, make([]MatcherRow, extra)...)
}

// BuildHeaderRows lists the headers by name, a row for each value, then extra
// blank rows.
func BuildHeaderRows(headers mock.Headers, extra int) []HeaderRow {
	rows := make([]HeaderRow, 0)
	for _, name := range slices.Sorted(maps.Keys(headers)) {
		for _, value := range headers[name] {
			rows = append(rows, HeaderRow{Name: name, Value: value})
		}
	}
	return append(rows, make([]HeaderRow, extra)...)
}

// ExtractBodyMatcher returns the matcher and value of a condition on the
// whole body; conditions on JSON fields are not editable in the form.
func ExtractBodyMatcher(body *mock.BodyCond) (string, string) {
	if body == nil || body.Whole == nil {
		return defaultMatcher, ""
	}
	op := string(body.Whole.Op)
	if op == "" {
		op = defaultMatcher
	}
	return op, body.Whole.Arg
}

// DurationString formats a positive duration; zero is blank.
func DurationString(d time.Duration) string {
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
