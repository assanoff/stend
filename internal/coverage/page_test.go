package coverage

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestFilePage_Monospace: the source on the page of a file is in a monospace
// font: the rule that sets it has the selector of the element with the source.
func TestFilePage_Monospace(t *testing.T) {
	src, out := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "a.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(out, "files"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := writeFilePage(Options{SrcDir: src, OutDir: out},
		&fileCov{relPath: "a.go", outName: "a.go.html"})
	if err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(filepath.Join(out, "files", "a.go.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), `<div class="src"><table>`) {
		t.Fatalf("the source is not in a table of .src:\n%s", page)
	}
	if !regexp.MustCompile(`(?m)^\.src table\{[^}]*font:[^}]*monospace`).Match(page) {
		t.Error("the table of the source has no monospace font")
	}
}
