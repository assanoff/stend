package projectfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func check(t *testing.T, path, text string, mode fs.FileMode) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != text {
		t.Errorf("%s = %q, %v, want %q", path, got, err, text)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != mode {
		t.Errorf("%s has mode %v, want %v", path, got, mode)
	}
}

func TestWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tests", "01.a", "a.hurl")
	if err := Write(path, []byte("one")); err != nil {
		t.Fatal(err)
	}
	check(t, path, "one", 0o644)
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := Write(path, []byte("two")); err != nil {
		t.Fatal(err)
	}
	check(t, path, "two", 0o640)
	left, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(left) != 1 {
		t.Errorf("the directory holds %v, %v, want the file alone", left, err)
	}
}

func TestCreate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scenarios", "flow.yaml")
	if err := Create(path, []byte("one")); err != nil {
		t.Fatal(err)
	}
	check(t, path, "one", 0o644)
	if err := Create(path, []byte("two")); !errors.Is(err, fs.ErrExist) {
		t.Errorf("Create() of a file that is there: error = %v, want %v", err, fs.ErrExist)
	}
	check(t, path, "one", 0o644)
}
