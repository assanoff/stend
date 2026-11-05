package hurl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// varFileArgs returns the paths from "--variables-file <path>" pairs in args order.
func varFileArgs(args []string) []string {
	var out []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--variables-file" {
			out = append(out, args[i+1])
		}
	}
	return out
}

// TestBuildArgs_VarFilesStack: the VarFiles stack is applied in order, missing
// files are skipped, ExtraVars come after (via --variable), and an empty
// VarFiles falls back to the default <dir>/vars.env next to the file.
func TestBuildArgs_VarFilesStack(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "01.a.hurl")
	writeFile(t, file, "")
	base := filepath.Join(dir, "vars.env")
	overlay := filepath.Join(dir, "vars.prod.env")
	writeFile(t, base, "host=localhost\n")
	writeFile(t, overlay, "host=prod\n")
	missing := filepath.Join(dir, "nope.env")

	t.Run("default vars.env when empty", func(t *testing.T) {
		got := varFileArgs(buildArgs(file, Options{Mode: ModeTest}))
		if len(got) != 1 || got[0] != base {
			t.Fatalf("default vars.env not added: %v", got)
		}
	})

	t.Run("no default vars.env when absent", func(t *testing.T) {
		empty := t.TempDir()
		f := filepath.Join(empty, "01.a.hurl")
		writeFile(t, f, "")
		if got := varFileArgs(buildArgs(f, Options{Mode: ModeTest})); len(got) != 0 {
			t.Fatalf("a missing default vars.env must not be added: %v", got)
		}
	})

	t.Run("stack order preserved, missing skipped", func(t *testing.T) {
		got := varFileArgs(buildArgs(file, Options{
			Mode:     ModeTest,
			VarFiles: []string{base, missing, overlay}, // missing is dropped
		}))
		want := []string{base, overlay}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("wrong stack order/filtering: got %v want %v", got, want)
		}
	})

	t.Run("explicit VarFiles suppress default", func(t *testing.T) {
		got := varFileArgs(buildArgs(file, Options{Mode: ModeTest, VarFiles: []string{overlay}}))
		if len(got) != 1 || got[0] != overlay {
			t.Fatalf("explicit VarFiles must override the default: %v", got)
		}
	})

	t.Run("ExtraVars come after var files", func(t *testing.T) {
		args := buildArgs(file, Options{Mode: ModeTest, VarFiles: []string{base}, ExtraVars: []string{"host=app:8080"}})
		vi, ei := indexOf(args, "--variables-file"), indexOf(args, "--variable")
		if vi < 0 || ei < 0 || ei < vi {
			t.Fatalf("--variable must come after --variables-file: %v", args)
		}
	})
}

func indexOf(ss []string, target string) int {
	for i, s := range ss {
		if s == target {
			return i
		}
	}
	return -1
}

// writeFile writes a file with the content, creating parent directories.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscover_DirsWithConfAndIgnore(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "tests", "01.foo", "02.b.hurl"), "")
	writeFile(t, filepath.Join(root, "tests", "01.foo", "01.a.hurl"), "")
	writeFile(t, filepath.Join(root, "tests", "02.bar", "01.c.hurl"), "")
	writeFile(t, filepath.Join(root, "tests", "02.bar", "suite.conf"), "before = none\nbetween = truncate:orders,items # comment\n")
	writeFile(t, filepath.Join(root, "tests", "03.skip", "01.d.hurl"), "")
	writeFile(t, filepath.Join(root, "tests", ".suiteignore"), "03.skip\n")
	// a directory without *.hurl is ignored
	if err := os.MkdirAll(filepath.Join(root, "tests", "04.empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	col, err := Discover(root)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(col.Suites) != 2 {
		t.Fatalf("want 2 suites, got %d: %+v", len(col.Suites), col.Suites)
	}

	foo := col.Suites[0]
	if foo.Name != "01.foo" || foo.Before != "remigrate" || foo.Between != "none" {
		t.Errorf("01.foo: wrong defaults: %+v", foo)
	}
	if len(foo.Files) != 2 || filepath.Base(foo.Files[0]) != "01.a.hurl" || filepath.Base(foo.Files[1]) != "02.b.hurl" {
		t.Errorf("01.foo: files not sorted: %v", foo.Files)
	}

	bar := col.Suites[1]
	if bar.Name != "02.bar" || bar.Before != "none" || bar.Between != "truncate:orders,items" {
		t.Errorf("02.bar: suite.conf not parsed: %+v", bar)
	}
}

func TestDiscover_SuiteListOrder(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "tests", "a", "01.x.hurl"), "")
	writeFile(t, filepath.Join(root, "tests", "b", "01.y.hurl"), "")
	// suite.list sets an explicit order (b before a) + comments/empty lines
	writeFile(t, filepath.Join(root, "tests", "suite.list"), "# order\nb\n\na\n")

	col, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(col.Suites) != 2 || col.Suites[0].Name != "b" || col.Suites[1].Name != "a" {
		t.Fatalf("suite.list order not respected: %+v", col.Suites)
	}
}

func TestSortedHurlFiles(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "03.c.hurl"), "")
	writeFile(t, filepath.Join(dir, "01.a.hurl"), "")
	writeFile(t, filepath.Join(dir, "notes.txt"), "")
	files, err := SortedHurlFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || filepath.Base(files[0]) != "01.a.hurl" {
		t.Fatalf("wrong .hurl sorting/filtering: %v", files)
	}
}

func TestBuildArgs_ToEntry(t *testing.T) {
	args := strings.Join(buildArgs("a.hurl", Options{Mode: ModeTest, ToEntry: 3}), " ")
	if !strings.Contains(args, "--to-entry 3 a.hurl") {
		t.Fatalf("--to-entry not passed before the file: %s", args)
	}
	if args := strings.Join(buildArgs("a.hurl", Options{Mode: ModeTest}), " "); strings.Contains(args, "--to-entry") {
		t.Fatalf("--to-entry without ToEntry: %s", args)
	}
}
