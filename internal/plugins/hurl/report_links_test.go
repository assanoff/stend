package hurl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	hurlcore "github.com/assanoff/stend/internal/hurl"
)

// TestReportLinkCoverage: the coverage report link shows up in the run header only
// once the report is built, and always next to the hurl HTML report link.
func TestReportLinkCoverage(t *testing.T) {
	root := t.TempDir()
	m := &module{workspaceRoot: root}

	if got := m.reportLink(); strings.Contains(got, "Coverage") {
		t.Error("no coverage report, yet the link is shown")
	} else if !strings.Contains(got, "HTML report") {
		t.Error("hurl report link is missing")
	}

	cov := filepath.Join(root, "report", "coverage")
	if err := os.MkdirAll(cov, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cov, "index.html"), []byte("<html></html>"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := m.reportLink()
	if !strings.Contains(got, "HTML report") || !strings.Contains(got, "Coverage") {
		t.Errorf("want both links, got: %s", got)
	}
	if !strings.Contains(got, `href="/api/hurl/report/coverage/"`) {
		t.Errorf("link must point to the directory (FileServer answers 301 otherwise): %s", got)
	}
}

// TestCleanReportDir: the pre-run cleanup leaves alone what is not of the report:
// files of the project, whose directory it may be, and the coverage report. That
// holds the raw counters, and covmeta is written only once at process start.
func TestCleanReportDir(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(parts ...string) string {
		p := filepath.Join(append([]string{dir}, parts...)...)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	const id = "f9fe35f9-67ed-402c-a933-e6e205d2f8df"
	removed := []string{
		mustWrite("index.html"), mustWrite("report.json"), mustWrite("junit.xml"),
		mustWrite("store", id+"-run.html"), mustWrite("store", id+"_response.json"),
	}
	kept := []string{
		mustWrite("coverage", "data", "covmeta.abc"),
		mustWrite("report.go"), mustWrite("templates", "a.tmpl"),
		mustWrite("store", "store.go"),
	}

	if err := hurlcore.RemoveReport(dir); err != nil {
		t.Fatal(err)
	}

	for _, p := range removed {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("stale report not removed: %s", p)
		}
	}
	for _, p := range kept {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("a file that is not of the report: %v", err)
		}
	}
	if err := hurlcore.RemoveReport(filepath.Join(dir, "none")); err != nil {
		t.Errorf("RemoveReport() without a report: %v", err)
	}
}
