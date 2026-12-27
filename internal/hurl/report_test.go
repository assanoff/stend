package hurl

import (
	"path/filepath"
	"testing"
)

// the fixture has the shape of a real report.json (hurl 8.0.1 --report-json):
// an array of files, each with entries[] holding asserts[]; a failed assert
// carries a message.
const reportFixture = `[
  {"filename":"01.a.hurl","success":true,"time":365,"entries":[
    {"index":1,"line":1,"time":363,"asserts":[
      {"line":2,"success":true},
      {"line":4,"success":true}
    ]}
  ]},
  {"filename":"02.b.hurl","success":false,"time":120,"entries":[
    {"index":1,"line":1,"time":118,"asserts":[
      {"line":2,"success":true},
      {"line":4,"success":false,"message":"Assert failure\n  expected: 200"}
    ]}
  ]}
]`

func TestParseReport_AndSummarize(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "report.json"), reportFixture)

	rep, err := ParseReport(dir)
	if err != nil {
		t.Fatalf("ParseReport: %v", err)
	}
	if len(rep) != 2 {
		t.Fatalf("want 2 files, got %d", len(rep))
	}

	s := rep.Summarize()
	if s.Files != 2 || s.FilesPassed != 1 {
		t.Errorf("files: %+v", s)
	}
	if s.Entries != 2 || s.Asserts != 4 || s.AssertsFailed != 1 {
		t.Errorf("counts: %+v", s)
	}
	if s.TimeMS != 485 {
		t.Errorf("time: want 485, got %d", s.TimeMS)
	}

	// per-file helpers
	if got := rep[0].assertCount(); got != 2 {
		t.Errorf("assertCount[0]: %d", got)
	}
	if fa := rep[1].FailedAsserts(); len(fa) != 1 || fa[0].Message == "" {
		t.Errorf("FailedAsserts[1]: %+v", fa)
	}
}

func TestParseReport_Missing(t *testing.T) {
	if _, err := ParseReport(t.TempDir()); err == nil {
		t.Fatal("want an error when report.json is missing")
	}
}

// A passed file whose entry 1 passed on its third attempt ([Options] retry):
// hurl reports every attempt as an entry of the same index, the failed ones with
// their failed asserts.
const retriedFixture = `[
  {"filename":"01.poll.hurl","success":true,"time":900,"entries":[
    {"index":1,"time":100,"asserts":[{"success":true},{"success":false,"message":"not yet"}]},
    {"index":1,"time":100,"asserts":[{"success":true},{"success":false,"message":"not yet"}]},
    {"index":1,"time":100,"asserts":[{"success":true},{"success":true}]},
    {"index":2,"time":50,"asserts":[{"success":true}]}
  ]}
]`

// TestReportRetries: an entry counts once, by its last attempt, so a passed file
// has every assert passed; its requests are every attempt sent.
func TestReportRetries(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "report.json"), retriedFixture)
	rep, err := ParseReport(dir)
	if err != nil {
		t.Fatal(err)
	}

	if got := rep[0].assertCount(); got != 3 {
		t.Errorf("assertCount = %d, want 3 (the last attempt of entry 1 and entry 2)", got)
	}
	if fa := rep[0].FailedAsserts(); len(fa) != 0 {
		t.Errorf("FailedAsserts = %+v, want none: the retries passed", fa)
	}
	want := Outcome{OK: true, TimeMS: 900, AssertsOK: 3, AssertsTotal: 3, Requests: 4, Counted: true}
	if got := rep[0].outcome(); got != want {
		t.Errorf("Outcome = %+v, want %+v", got, want)
	}
	if s := rep.Summarize(); s.Entries != 2 || s.Asserts != 3 || s.AssertsFailed != 0 {
		t.Errorf("Summarize = %+v, want 2 entries, 3 asserts, none failed", s)
	}
}
