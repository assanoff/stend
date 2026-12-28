package coverage

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseProfile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "c.out")
	// A file name in the profile is import path + base name; the block
	// coordinates are line.column,line.column, then the statement and run counts.
	body := "mode: atomic\n" +
		"example.com/m/internal/a/x.go:10.2,12.3 2 7\n" +
		"example.com/m/internal/a/x.go:14.2,15.3 1 0\n" +
		"example.com/m/internal/b/y.go:3.1,3.9 1 0\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	files, err := parseProfile(p)
	if err != nil {
		t.Fatalf("parseProfile: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("files = %d, want 2", len(files))
	}

	x := files["example.com/m/internal/a/x.go"]
	if x == nil {
		t.Fatal("x.go not parsed")
	}
	if x.importPath != "example.com/m/internal/a" {
		t.Errorf("importPath = %q", x.importPath)
	}
	if x.stmts != 3 || x.covered != 2 {
		t.Errorf("stmts=%d covered=%d, want 3/2", x.stmts, x.covered)
	}
	if got := x.percent(); got < 66.6 || got > 66.7 {
		t.Errorf("percent = %.2f", got)
	}
}

func TestLineStates(t *testing.T) {
	f := &fileCov{blocks: []block{
		{startLine: 1, endLine: 3, numStmt: 2, count: 5},
		{startLine: 3, endLine: 3, numStmt: 1, count: 0}, // one-line `if … { return }`
		{startLine: 6, endLine: 6, numStmt: 1, count: 0},
	}}
	states, counts := lineStates(f, 8)

	want := map[int]lineState{
		1: lineCovered,
		2: lineCovered,
		3: linePartial, // the line has both an executed and an unexecuted block
		4: lineNeutral,
		6: lineUncovered,
		8: lineNeutral,
	}
	for line, w := range want {
		if states[line] != w {
			t.Errorf("line %d: state %d, want %d", line, states[line], w)
		}
	}
	if counts[1] != 5 {
		t.Errorf("counts[1] = %d, want 5", counts[1])
	}
	if counts[6] != 0 {
		t.Errorf("counts[6] = %d, want 0", counts[6])
	}
}

func TestMetaFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a[b")
	if got, err := MetaFiles(dir); err != nil || got != 0 {
		t.Errorf("MetaFiles() without the directory = %d, %v, want 0", got, err)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"covmeta.a", "covmeta.b", "covcounters.a.1.1"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := MetaFiles(dir); err != nil || got != 2 {
		t.Errorf("MetaFiles() = %d, %v, want 2", got, err)
	}
}
