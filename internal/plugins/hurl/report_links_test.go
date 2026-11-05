package hurl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReportLinkCoverage: the coverage report link shows up in the run header only
// once the report is built, and always next to the hurl HTML report link.
func TestReportLinkCoverage(t *testing.T) {
	root := t.TempDir()
	m := &Module{workspaceRoot: root}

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

// TestCleanReportDir: the pre-run cleanup leaves the coverage report alone: it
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
	stale := mustWrite("index.html")
	staleNested := mustWrite("tests", "report.json")
	kept := mustWrite("coverage", "data", "covmeta.abc")

	cleanReportDir(dir)

	for _, p := range []string{stale, staleNested} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("stale report not removed: %s", p)
		}
	}
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("coverage data removed: %v", err)
	}
}
