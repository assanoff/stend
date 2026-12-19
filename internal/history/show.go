package history

// What stend runs and the pages of stend server show of the history, the
// same way.

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
)

// ShortTime is the layout of a time in a list of runs: Dec 19 10:23.
const ShortTime = "Jan 02 15:04"

// Holder names who holds the environment, for a person: "a person", or
// "the failed run <id>".
func (h Hold) Holder() string {
	if h.By == ByUser {
		return "a person"
	}
	return "the failed run " + h.By
}

// Label returns the state of the run r as a list of runs shows it: its
// status; "waiting: held until <until>" for a queued run whose stand hold
// holds at now, the end of the hold as until writes it; "canceling" for a
// running run whose cancel was requested.
func (r Run) Label(hold Hold, now time.Time,
	until func(time.Time) string) string {
	switch {
	case r.Waiting(hold, now):
		return "waiting: held until " + until(hold.Until)
	case r.Canceling():
		return "canceling"
	}
	return string(r.Status)
}

// Waiting tells whether the run r is queued and waits at now for hold,
// the hold of its stand, to end.
func (r Run) Waiting(hold Hold, now time.Time) bool {
	return r.Status == Queued && hold.Active(now)
}

// Canceling tells whether the run r runs and its cancel was requested.
func (r Run) Canceling() bool {
	return r.Status == Running && r.CancelRequested
}

// RunFiles tells which files of a run its directory keeps: the report, the
// coverage report and the log.
type RunFiles struct {
	Report, Coverage, Log bool
}

// Note returns what the list of the files f of the run r says below them,
// in lower case and without a full stop: why there are none, or that the
// report may hold earlier runs too; "" when there is nothing to say.
func (f RunFiles) Note(r Run) string {
	kept := f != RunFiles{}
	switch {
	case !kept && !r.Status.Final():
		return "no files yet: the report and the coverage report are kept " +
			"when the run ends"
	case !kept:
		return "no report, coverage report or log is kept for this run"
	case f.Report && r.Stand == "":
		return "the report may hold earlier runs too: without " +
			".stend/stend.yaml hurl adds each run to the report/ of the " +
			"project"
	}
	return ""
}

// FormatDuration returns d for a person, to the second: 45s, 3m05s, 1h02m.
func FormatDuration(d time.Duration) string {
	d = max(d.Round(time.Second), 0)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", d/time.Second)
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", d/time.Minute,
			d%time.Minute/time.Second)
	}
	return fmt.Sprintf("%dh%02dm", d/time.Hour, d%time.Hour/time.Minute)
}

// SuiteFile returns the suite of file, a path of the project with slashes
// (tests/<suite>/<file>.hurl), and the file in the suite.
func SuiteFile(file string) (suite, name string) {
	rest, _ := strings.CutPrefix(file, "tests/")
	suite, name, ok := strings.Cut(rest, "/")
	if !ok {
		return path.Dir(file), path.Base(file)
	}
	return suite, name
}

// ResultGroup is the results of a suite, a file or a variant, in the order
// they ran, and how many of them passed.
type ResultGroup struct {
	Name    string
	Results []Result
	Passed  int
}

// Failed tells whether a result of g failed.
func (g ResultGroup) Failed() bool {
	return g.Passed < len(g.Results)
}

// GroupResults returns results grouped by what key gives each, the groups
// in the order of their first result.
func GroupResults(results []Result, key func(Result) string) []ResultGroup {
	var groups []ResultGroup
	at := map[string]int{}
	for _, res := range results {
		k := key(res)
		i, ok := at[k]
		if !ok {
			i = len(groups)
			at[k] = i
			groups = append(groups, ResultGroup{Name: k})
		}
		groups[i].Results = append(groups[i].Results, res)
		if res.OK {
			groups[i].Passed++
		}
	}
	return groups
}

// SuiteOf returns the suite of the result res, the key of the groups of
// its suites.
func SuiteOf(res Result) string {
	suite, _ := SuiteFile(res.File)
	return suite
}

// FailedFirst orders the items of list that failed before those that
// passed, each in the order they were in.
func FailedFirst[T any](list []T, failed func(T) bool) {
	slices.SortStableFunc(list, func(a, b T) int {
		return passedRank(failed(a)) - passedRank(failed(b))
	})
}

// passedRank is 0 for an item that failed, 1 for one that passed.
func passedRank(failed bool) int {
	if failed {
		return 0
	}
	return 1
}
