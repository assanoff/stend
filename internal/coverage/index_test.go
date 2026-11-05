package coverage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// buildIndex builds index.html from synthetic data (no covdata or sources).
func buildIndex(t *testing.T) (dir string) {
	t.Helper()
	dir = t.TempDir()
	files := []*fileCov{
		{relPath: "internal/a/one.go", outName: "internal__a__one.go.html", stmts: 10, covered: 2},
		{relPath: "internal/a/two.go", outName: "internal__a__two.go.html", stmts: 5, covered: 5},
		{relPath: "internal/b/three.go", outName: "internal__b__three.go.html", stmts: 20, covered: 9},
		{relPath: "main.go", outName: "main.go.html", stmts: 3, covered: 0},
	}
	sum := Summary{Files: len(files), IndexPath: filepath.Join(dir, "index.html")}
	for _, f := range files {
		sum.Statements += f.stmts
		sum.Covered += f.covered
	}
	if err := writeIndex(Options{OutDir: dir, Title: "test"}, files, sum); err != nil {
		t.Fatalf("writeIndex: %v", err)
	}
	return dir
}

// TestIndexGrouping: a single table with a package row and its files below it,
// percentages on both levels, and package totals matching the sum of its files.
func TestIndexGrouping(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(buildIndex(t), "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)

	if n := strings.Count(s, "<table"); n != 1 {
		t.Errorf("%d tables in the report, want one (packages and files combined)", n)
	}
	if n := strings.Count(s, `class="pkg"`); n != 3 {
		t.Errorf("%d package rows, want 3", n)
	}
	if n := strings.Count(s, `class="file"`); n != 4 {
		t.Errorf("%d file rows, want 4", n)
	}
	// internal/a: 15 statements, 8 uncovered → 46.7%
	if !strings.Contains(s, `<tr class="pkg" data-path="internal/a" data-stmts="15" data-missed="8"`) {
		t.Error("the internal/a package row doesn't match the sum of its files")
	}
	// Numeric column headers are aligned with their values.
	for _, th := range []string{`data-label="statements" class="num"`, `data-label="%"          class="num"`} {
		if !strings.Contains(s, th) {
			t.Errorf("header not marked as numeric: %s", th)
		}
	}
}

// TestIndexScript runs the report script on a minimal DOM: click sorting,
// group expansion and filtering. Needs node; skipped without it.
func TestIndexScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found: skipping the report script check")
	}
	cmd := exec.Command(node, filepath.Join("testdata", "domcheck.js"),
		filepath.Join(buildIndex(t), "index.html"))
	out, err := cmd.CombinedOutput()
	t.Log("\n" + string(out))
	if err != nil {
		t.Fatalf("report script check failed: %v", err)
	}
}
