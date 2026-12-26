package hurl

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The reports of testdata/merge are of hurl 8.0.1, the hurl of the image of
// stend: whole of one hurl that ran the suites in order, part1 and part2 of
// two that shared them, part1 with 03.c before 02.b. 02.b ran in two matrix
// variants, and the file of 01.a failed.

// mergeSuites are the suites of testdata/merge.
var mergeSuites = []Suite{{Name: "01.a"}, {Name: "02.b"}, {Name: "03.c"}}

// copyPart copies the report name of testdata/merge into a new directory,
// with a file in its store.
func copyPart(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "merge",
		name))); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "store"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "store", name+"-run.html"),
		[]byte(name), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// comparableReport returns the file name of dir without what differs between two
// runs of the same files: ids, times and durations.
func comparableReport(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, r := range []struct{ pattern, with string }{
		{`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}`, "ID"},
		{`<div class="date">[^<]*`, "DATE"},
		{`<td>[-0-9T:.+]*</td>`, "TIME"},
		{`data-(duration|timestamp)="\d+"`, "TIME"},
		{`"(begin_call|end_call)":"[^"]*"`, "TIME"},
		{`"(app_connect|connect|name_lookup|pre_transfer|start_transfer` +
			`|total|time)":\d+`, "TIME"},
		{`"name":"Date","value":"[^"]*"`, "DATE"},
	} {
		s = regexp.MustCompile(r.pattern).ReplaceAllString(s, r.with)
	}
	return s
}

// TestMergeReports: the report of two hurls is the one a single hurl leaves,
// in the order of the suites, whatever the order of the parts.
func TestMergeReports(t *testing.T) {
	parts := []ReportPart{{Dir: copyPart(t, "part1")},
		{Dir: copyPart(t, "part2")}}
	whole := filepath.Join("testdata", "merge", "whole")
	for range 2 {
		dir := t.TempDir()
		if err := MergeReports(dir, parts, mergeSuites); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"report.json", "index.html"} {
			got := comparableReport(t, dir, name)
			if want := comparableReport(t, whole, name); got != want {
				t.Errorf("%s:\n%s\nwant:\n%s", name, got, want)
			}
		}
		for _, name := range []string{"part1", "part2"} {
			if !FileExists(filepath.Join(dir, "store", name+"-run.html")) {
				t.Errorf("the store of %s is not there", name)
			}
		}
		rep, err := ParseReport(dir)
		if err != nil {
			t.Fatal(err)
		}
		if s := rep.Summarize(); s.Files != 6 || s.FilesPassed != 5 {
			t.Errorf("summary %+v, want 6 files, 5 passed", s)
		}
		slices.Reverse(parts)
	}
}

// TestMergeReports_Unknown: a page that is not hurl's as stend knows it, or
// does not match report.json, is an error, not a report without files.
func TestMergeReports_Unknown(t *testing.T) {
	for _, tt := range []struct{ old, text, err string }{
		{"<tbody>", "<main>", "has no table of files"},
		{"</tr>", "", "index.html has 0 rows, report.json 1 entries"},
	} {
		part := copyPart(t, "part2")
		path := filepath.Join(part, "index.html")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(data),
			tt.old, tt.text)), 0o600); err != nil {
			t.Fatal(err)
		}
		err = MergeReports(t.TempDir(), []ReportPart{{Dir: part}}, mergeSuites)
		if err == nil || !strings.Contains(err.Error(), tt.err) {
			t.Errorf("err = %v, want %q", err, tt.err)
		}
	}
}
