package scenario

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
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
