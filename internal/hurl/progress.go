package hurl

import (
	"crypto/rand"
	"time"
)

// ProgressType is the step of a run a Progress reports.
type ProgressType string

const (
	ProgressStart   ProgressType = "start"   // the run starts: Files, Total
	ProgressRunning ProgressType = "running" // a file starts: File
	ProgressDone    ProgressType = "done"    // a file ends: File, Result
	ProgressEnd     ProgressType = "end"     // the run ends: Aborted
)

// Progress is one step of a run as a runner reports it to the stend UI (POST
// /api/hurl/progress), so the Hurl navigation shows a run made elsewhere (`stend
// suite` on the host) as it goes. Paths are relative to the service directory
// (tests/<suite>/<file>.hurl), with slashes: the runner and the stend see the
// project at different places.
type Progress struct {
	Run     string       `json:"run"`               // id of the run (NewRunID)
	Type    ProgressType `json:"type"`              // the step
	Service string       `json:"service,omitempty"` // name of the service (the project directory)
	Files   []string     `json:"files,omitempty"`   // start: the files of the run
	Total   int          `json:"total,omitempty"`   // start: file runs to go (files × matrix variants)
	File    string       `json:"file,omitempty"`    // running, done: the file
	Result  *Outcome     `json:"result,omitempty"`  // done: how the file went
	Aborted bool         `json:"aborted,omitempty"` // end: the run stopped before its last file
}

// Outcome is how one run of a file went: what the navigation shows next to the
// file. Asserts and requests are counted only from a report (Counted).
type Outcome struct {
	OK           bool `json:"ok"`
	TimeMS       int  `json:"timeMS"`
	AssertsOK    int  `json:"assertsOk"`
	AssertsTotal int  `json:"assertsTotal"`
	Requests     int  `json:"requests"`
	Counted      bool `json:"counted"`
}

// NewRunID returns a new id of a run: 80 random bits.
func NewRunID() string { return rand.Text()[:16] }

// Outcome is how the file went in this run of it: the asserts of the last
// attempt of every entry, the requests of every attempt.
func (f FileResult) Outcome() Outcome {
	total := f.AssertCount()
	return Outcome{
		OK:           f.Success,
		TimeMS:       f.TimeMS,
		AssertsOK:    total - len(f.FailedAsserts()),
		AssertsTotal: total,
		Requests:     len(f.Entries),
		Counted:      true,
	}
}

// Last returns the latest run of the file in the report: hurl appends every run
// to one report, and a matrix runs a file once per variant.
func (r Report) Last(filename string) (FileResult, bool) {
	for i := len(r) - 1; i >= 0; i-- {
		if r[i].Filename == filename {
			return r[i], true
		}
	}
	return FileResult{}, false
}

// RunOutcome is how the run of file with opts went, which ended ok after
// elapsed: from the report the run wrote (ModeReport), otherwise only ok and the
// elapsed time. With opts.Remote the report names the file by the path hurl
// saw there.
func RunOutcome(file string, opts Options, ok bool, elapsed time.Duration) Outcome {
	if opts.Mode == ModeReport {
		name := file
		if opts.Remote != nil {
			if p, err := opts.Remote.Path(file); err == nil {
				name = p
			}
		}
		if rep, err := ParseReport(reportDir(opts)); err == nil {
			if f, found := rep.Last(name); found {
				return f.Outcome()
			}
		}
	}
	return Outcome{OK: ok, TimeMS: int(elapsed.Milliseconds())}
}
