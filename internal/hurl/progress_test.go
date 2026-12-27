package hurl

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeReportJSON writes report.json with body into dir.
func writeReportJSON(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "report.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A report of three runs: a.hurl failed, then b.hurl, then a.hurl again passed
// (the next matrix variant): hurl appends every run to the same report.
const threeRuns = `[
 {"filename":"/p/tests/01.s/a.hurl","success":false,"time":9,
  "entries":[{"index":1,"asserts":[{"success":true},{"success":false,"message":"boom"}]}]},
 {"filename":"/p/tests/01.s/b.hurl","success":true,"time":4,"entries":[{"index":1,"asserts":[]}]},
 {"filename":"/p/tests/01.s/a.hurl","success":true,"time":7,
  "entries":[{"index":1,"asserts":[{"success":true},{"success":true}]},{"index":2,"asserts":[{"success":true}]}]}
]`

// TestReportLast: the outcome of a file is its latest run in the report.
func TestReportLast(t *testing.T) {
	dir := t.TempDir()
	writeReportJSON(t, dir, threeRuns)
	rep, err := ParseReport(dir)
	if err != nil {
		t.Fatal(err)
	}

	got, ok := rep.last("/p/tests/01.s/a.hurl")

	if !ok || !got.Success || got.TimeMS != 7 {
		t.Errorf("Last(a.hurl) = %+v, %v: want the second run (passed, 7ms)", got, ok)
	}
	if _, ok := rep.last("/p/tests/01.s/c.hurl"); ok {
		t.Error("Last(c.hurl): a file the report does not have is found")
	}
}

// TestRunOutcome: a run that wrote a report has its asserts and requests counted
// from it; a run without a report has only its result and its time.
func TestRunOutcome(t *testing.T) {
	dir := t.TempDir()
	writeReportJSON(t, dir, threeRuns)
	report := Options{Mode: ModeReport, ReportDir: dir}
	tests := []struct {
		name string
		file string
		opts Options
		ok   bool
		want Outcome
	}{
		{
			name: "run without asserts in the report",
			file: "/p/tests/01.s/b.hurl",
			opts: report,
			ok:   true,
			want: Outcome{OK: true, TimeMS: 4, Requests: 1, Counted: true},
		},
		{
			name: "latest of two runs",
			file: "/p/tests/01.s/a.hurl",
			opts: report,
			ok:   true,
			want: Outcome{OK: true, TimeMS: 7, AssertsOK: 3, AssertsTotal: 3, Requests: 2, Counted: true},
		},
		{
			name: "run without a report",
			file: "/p/tests/01.s/a.hurl",
			opts: Options{Mode: ModeTest},
			ok:   false,
			want: Outcome{OK: false, TimeMS: 1500},
		},
		{
			name: "file missing from the report",
			file: "/p/tests/01.s/c.hurl",
			opts: report,
			ok:   true,
			want: Outcome{OK: true, TimeMS: 1500},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RunOutcome(tt.file, tt.opts, tt.ok, 1500*time.Millisecond)

			if got != tt.want {
				t.Errorf("RunOutcome = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestNewRunID: every run has an id of its own.
func TestNewRunID(t *testing.T) {
	a, b := NewRunID(), NewRunID()
	if a == "" || a == b {
		t.Errorf("NewRunID() = %q, %q: want two different ids", a, b)
	}
}
