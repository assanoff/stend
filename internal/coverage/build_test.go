package coverage

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeFiles writes files, by their path, under dir.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// offline keeps the go command of the test off the network and away from
// the settings of this machine.
func offline(t *testing.T) {
	t.Helper()
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
}

// counters builds the module src with coverage, runs it and returns the
// directory of its counters.
func counters(t *testing.T, src string) string {
	t.Helper()
	return runApp(t, buildApp(t, src), "")
}

// buildApp builds the module src with coverage.
func buildApp(t *testing.T, src string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "app")
	build := exec.CommandContext(t.Context(), "go", "build", "-cover",
		"-coverpkg=example.com/m,example.com/m/good", "-o", bin, ".")
	build.Dir = src
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// runApp runs the application bin once with each of args and returns the
// directory of the counters of all the runs.
func runApp(t *testing.T, bin string, args ...string) string {
	t.Helper()
	data := t.TempDir()
	for _, arg := range args {
		app := exec.CommandContext(t.Context(), bin, arg)
		app.Env = append(os.Environ(), "GOCOVERDIR="+data)
		if out, err := app.CombinedOutput(); err != nil {
			t.Fatalf("run the application: %v\n%s", err, out)
		}
	}
	return data
}

// TestBuild_Copies: the counters of the copies of an application add up to
// those of one application that did the work of all of them.
func TestBuild_Copies(t *testing.T) {
	offline(t)
	src := t.TempDir()
	writeFiles(t, src, map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.24\n",
		"main.go": "package main\n\nimport (\n\t\"os\"\n\n" +
			"\t\"example.com/m/good\"\n)\n\n" +
			"func main() {\n\tgood.F(os.Args[1])\n}\n",
		"good/good.go": "package good\n\nfunc F(s string) int {\n" +
			"\tswitch s {\n\tcase \"a\":\n\t\treturn 1\n" +
			"\tcase \"b\":\n\t\treturn 2\n\t}\n\treturn 3\n}\n",
	})
	bin := buildApp(t, src)
	build := func(dirs ...string) (Summary, string) {
		t.Helper()
		out := t.TempDir()
		sum, err := Build(Options{DataDirs: dirs, SrcDir: src, OutDir: out})
		if err != nil {
			t.Fatal(err)
		}
		profile, err := os.ReadFile(filepath.Join(out, "coverage.out"))
		if err != nil {
			t.Fatal(err)
		}
		return sum, string(profile)
	}
	a, b := runApp(t, bin, "a"), runApp(t, bin, "b")
	one, _ := build(a)
	whole, wantProfile := build(runApp(t, bin, "a", "b"))
	sum, profile := build(a, b)
	if sum.Covered != whole.Covered || sum.Statements != whole.Statements ||
		sum.Covered != one.Covered+1 {
		t.Errorf("covered %d/%d, want %d/%d, and one more than the %d of "+
			"the first copy", sum.Covered, sum.Statements, whole.Covered,
			whole.Statements, one.Covered)
	}
	if profile != wantProfile {
		t.Errorf("profile:\n%s\nwant:\n%s", profile, wantProfile)
	}

	// a copy whose application wrote nothing would count as not covered
	_, err := Build(Options{DataDirs: []string{a, t.TempDir()}, SrcDir: src,
		OutDir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "no data in ") {
		t.Errorf("err = %v, want one of the empty directory", err)
	}
}

// TestBuild_BrokenPackages: packages of the sources that go cannot load, by
// an import of a module that is not on this machine or by their own files,
// do not cost the report the packages of the application.
func TestBuild_BrokenPackages(t *testing.T) {
	offline(t)
	src := t.TempDir()
	writeFiles(t, src, map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.24\n\n" +
			"require private.invalid/x v1.0.0\n",
		"main.go": "package main\n\nimport \"example.com/m/good\"\n\n" +
			"func main() {\n\tgood.F(1)\n}\n",
		"good/good.go": "package good\n\nfunc F(n int) int {\n" +
			"\tif n > 1 {\n\t\treturn 2\n\t}\n\treturn 1\n}\n",
		"private/private.go": "package private\n\n" +
			"import _ \"private.invalid/x\"\n",
		"mixed/a.go": "package a\n",
		"mixed/b.go": "package b\n",
	})
	data, out := counters(t, src), t.TempDir()

	sum, err := Build(Options{DataDirs: []string{data}, SrcDir: src, OutDir: out})
	if err != nil {
		t.Fatal(err)
	}
	if sum.Files != 2 || sum.Statements != 4 || sum.Covered != 3 {
		t.Errorf("files %d, statements %d, covered %d; want 2, 4, 3",
			sum.Files, sum.Statements, sum.Covered)
	}
	if len(sum.LeftOut) != 0 {
		t.Errorf("left out %q, want none", sum.LeftOut)
	}
	for _, name := range []string{"index.html", "files/good__good.go.html"} {
		if _, err := os.Stat(filepath.Join(out, name)); err != nil {
			t.Error(err)
		}
	}

	// a package that is gone from the sources is named, the rest stays
	if err := os.RemoveAll(filepath.Join(src, "good")); err != nil {
		t.Fatal(err)
	}
	sum, err = Build(Options{DataDirs: []string{data}, SrcDir: src, OutDir: out})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"example.com/m/good"}; sum.Files != 1 ||
		!slices.Equal(sum.LeftOut, want) {
		t.Errorf("files %d, left out %q; want 1, %q", sum.Files, sum.LeftOut,
			want)
	}
}

// TestListPackages_NoModule: sources that are no module are an error, not
// an empty report.
func TestListPackages_NoModule(t *testing.T) {
	offline(t)
	src := t.TempDir()
	writeFiles(t, src, map[string]string{"main.go": "package main\n"})
	_, err := listPackages(src)
	if err == nil || !strings.HasPrefix(err.Error(), "go list: ") {
		t.Errorf("err = %v, want one of go list", err)
	}
}
