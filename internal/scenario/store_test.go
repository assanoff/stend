package scenario

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The resolver reads the tests of the service, and no other file by any path
// or link.
func TestDirResolver(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "orders")
	for name, text := range map[string]string{
		"outside.hurl":                  "secret",
		"orders/.env":                   "secret",
		"orders/other.hurl":             "secret",
		"orders/tests/vars.env":         "secret",
		"orders/tests/01.a/01.get.hurl": "GET http://x",
	} {
		path := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"out.hurl":    filepath.Join(base, "outside.hurl"),
		"inside.hurl": filepath.Join("01.a", "01.get.hurl"),
	} {
		if err := os.Symlink(target, filepath.Join(dir, "tests", link)); err != nil {
			t.Skipf("no symbolic links here: %v", err)
		}
	}

	resolve := DirResolver(dir)
	for _, ref := range []string{"tests/01.a/01.get.hurl",
		"./tests/01.a/../01.a/01.get.hurl", "tests/inside.hurl"} {
		if got, err := resolve(ref); got != "GET http://x" || err != nil {
			t.Errorf("resolve(%q) = %q, %v, want the test", ref, got, err)
		}
	}
	for _, ref := range []string{"", ".", "tests", "tests/", ".env", "other.hurl",
		"tests/vars.env", "../outside.hurl", "tests/../../outside.hurl",
		"tests/out.hurl", "/etc/passwd", filepath.Join(base, "outside.hurl"),
		"../../../../proc/self/environ"} {
		if got, err := resolve(ref); got != "" || !errors.Is(err, ErrRef) {
			t.Errorf("resolve(%q) = %q, %v, want ErrRef", ref, got, err)
		}
	}
	_, err := resolve("tests/none.hurl")
	if !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrRef) {
		t.Errorf("a missing test: %v, want only that it does not exist", err)
	}
}

// TestMarshal_ReadsBack: what is saved can be read again, also a text that starts
// with a blank line or a space, which it loses.
func TestMarshal_ReadsBack(t *testing.T) {
	const text = "GET http://a/\nHTTP 200\n"
	for name, tt := range map[string]struct{ in, want string }{
		"as is":        {text, text},
		"blank line":   {"\n" + text, text},
		"spaces":       {"  " + text, text},
		"blank at end": {text + "\n\n", text + "\n\n"},
	} {
		t.Run(name, func(t *testing.T) {
			in := &Scenario{Name: "flow", Description: tt.in,
				Steps: []Step{{Name: "x", Hurl: tt.in}, {Ref: "tests/01.a/a.hurl"}}}
			data, err := Marshal(in)
			if err != nil {
				t.Fatal(err)
			}
			got, err := Parse(data)
			if err != nil {
				t.Fatalf("read it back: %v\n%s", err, data)
			}
			if got.Description != tt.want || len(got.Steps) != 2 ||
				got.Steps[0].Hurl != tt.want || got.Steps[1] != in.Steps[1] {
				t.Errorf("got %+v, want the text %q\n%s", got, tt.want, data)
			}
			if in.Steps[0].Hurl != tt.in {
				t.Errorf("Marshal() changed the step to %q", in.Steps[0].Hurl)
			}
		})
	}
}

func TestDiscover(t *testing.T) {
	root := filepath.Join(t.TempDir(), "a[b]")
	if got, err := Discover(root); err != nil || len(got) != 0 {
		t.Errorf("Discover() without scenarios = %q, %v, want none", got, err)
	}
	dir := filepath.Join(root, "scenarios")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"b.scenario.yaml", "a.scenario.yaml", "x.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{filepath.Join(dir, "a.scenario.yaml"),
		filepath.Join(dir, "b.scenario.yaml")}
	if got, err := Discover(root); err != nil || !slices.Equal(got, want) {
		t.Errorf("Discover() = %q, %v, want %q", got, err, want)
	}
}
