package shell

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestIconHTML(t *testing.T) {
	got := IconHTML("play", true, "text-success")
	for _, want := range []string{
		`class="icon icon-filled text-success"`,
		`viewBox="0 0 24 24"`,
		`aria-hidden="true"`,
		icons["play"],
	} {
		if !strings.Contains(got, want) {
			t.Errorf("IconHTML(play) = %s, want it to contain %s", got, want)
		}
	}
	if strings.Contains(got, "data-icon-missing") {
		t.Errorf("IconHTML(play) marks a known icon missing: %s", got)
	}

	missing := IconHTML("no-such-icon", false, `"><x`)
	if !strings.Contains(missing, `data-icon-missing="no-such-icon"`) {
		t.Errorf("unknown icon is not marked: %s", missing)
	}
	if strings.Contains(missing, `"><x`) {
		t.Errorf("extra classes are not escaped: %s", missing)
	}
}

// iconCallRE matches a literal icon name passed to Icon or IconHTML.
var iconCallRE = regexp.MustCompile(`\bIcon(?:HTML)?\("([^"]+)"`)

// TestIconNamesExist walks the templates and Go sources under internal/ and
// checks that every literal icon name is in the embedded set.
func TestIconNamesExist(t *testing.T) {
	root := filepath.Join("..", "..")
	seen := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() || strings.HasSuffix(name, "_templ.go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		if !strings.HasSuffix(name, ".templ") && !strings.HasSuffix(name, ".go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range iconCallRE.FindAllStringSubmatch(string(src), -1) {
			seen++
			if _, ok := icons[m[1]]; !ok {
				t.Errorf("%s: icon %q is not in the embedded set (icon.go)", path, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen == 0 {
		t.Fatal("found no icon calls; is the walk root right?")
	}
}
