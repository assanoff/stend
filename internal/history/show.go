package history

// What stend runs and the pages of stend server show of the history, the
// same way.

import (
	"fmt"
	"path"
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
	case r.Status == Queued && hold.Active(now):
		return "waiting: held until " + until(hold.Until)
	case r.Status == Running && r.CancelRequested:
		return "canceling"
	}
	return string(r.Status)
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
