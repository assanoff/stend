package hurl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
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
	writeFile(t, filepath.Join(root, "tests", "02.bar", "suite.conf"), "before = none\nbetween = truncate:orders,items # comment\nseed = catalog, orders-10k,\n")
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
	if want := []string{"catalog", "orders-10k"}; foo.Seed != nil || !slices.Equal(bar.Seed, want) {
		t.Errorf("seeds %q and %q, want none and %q", foo.Seed, bar.Seed, want)
	}

	// a suite that Discover leaves out still loads by its name
	if skip, err := LoadSuite(root, "03.skip"); err != nil || skip.Name != "03.skip" || len(skip.Files) != 1 || skip.Before != "remigrate" {
		t.Errorf("03.skip: %+v, want its file and the defaults", skip)
	}
}

// TestDiscover_ConfMistakes: a suite.conf with a line that means nothing is an
// error with the line, not a suite with the defaults, whose reset recreates the
// database. The UI still gets the suite, with the error.
func TestDiscover_ConfMistakes(t *testing.T) {
	tests := []struct {
		name string
		conf string
		want []string // the lines of the error, none for no error
	}{
		{"known", "# a comment\n\nbefore = none # why\nbetween = none\nenv = A\n" +
			"seed = s\n [ matrix ]\nA = 1, 2\nseed = x, y\n", nil},
		{"key", "befor = none\n",
			[]string{`suite.conf:1: unknown key "befor": the keys are before, between, env and seed`}},
		{"section", "before = none\n[matrx]\nmode = a, b\n",
			[]string{"suite.conf:2: unknown section [matrx]: the only one is [matrix]"}},
		{"no value", "before none\n",
			[]string{`suite.conf:1: "before none" is neither key = value nor a [section]`}},
		{"reset in the matrix", "[matrix]\nmode = off, on\nbefore = none\n",
			[]string{"suite.conf:3: before is not a variable of the matrix: write it above [matrix]"}},
		{"every line", "befor = none\nbetwen = none\n", []string{
			`suite.conf:1: unknown key "befor"`, `suite.conf:2: unknown key "betwen"`}},
		{"a line too long", "before = none\nseed = " + strings.Repeat("s", bufio.MaxScanTokenSize),
			[]string{"read suite.conf after line 1: "}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "tests", "01.a")
			writeFile(t, filepath.Join(dir, "01.a.hurl"), "")
			writeFile(t, filepath.Join(dir, "suite.conf"), tt.conf)
			col, err := Discover(root)
			_, errMatrix := LoadMatrix(dir)
			if col == nil || len(col.Suites) != 1 {
				t.Fatalf("Discover() = %+v, want the suite", col)
			}
			if tt.want == nil {
				if err != nil || errMatrix != nil || col.Suites[0].ConfErr != nil {
					t.Fatalf("errors %v, %v, %v, want none", err, errMatrix,
						col.Suites[0].ConfErr)
				}
				return
			}
			for _, got := range []error{err, errMatrix, col.Suites[0].ConfErr} {
				for _, want := range tt.want {
					if got == nil || !strings.Contains(got.Error(), want) {
						t.Errorf("error %v, want %q", got, want)
					}
				}
			}
			if err != nil && !strings.HasPrefix(err.Error(), "suite 01.a: ") {
				t.Errorf("error %v does not name the suite", err)
			}
		})
	}
}

// TestDiscover_ConfUnreadable: a suite.conf that cannot be read is an error,
// not a suite without one.
func TestDiscover_ConfUnreadable(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "tests", "01.a", "01.a.hurl"), "")
	conf := filepath.Join(root, "tests", "01.a", "suite.conf")
	if err := os.Mkdir(conf, 0o755); err != nil { // fails for root too
		t.Fatal(err)
	}
	if _, err := Discover(root); err == nil || !strings.Contains(err.Error(), "suite.conf") {
		t.Errorf("Discover() error = %v, want one that names suite.conf", err)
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

// fakeRemote is a Remote that sees the files under root by their paths
// relative to root. Its Run records the arguments, writes stdout and stderr
// and returns code and err; with cancel it ends the context of the run first.
type fakeRemote struct {
	root           string
	code           int
	err            error
	stdout, stderr string
	cancel         context.CancelFunc
	report         string // report.json of a run with a report

	args []string
	last RemoteRun
	runs int
}

func (r *fakeRemote) Path(p string) (string, error) {
	rel, err := filepath.Rel(r.root, p)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s is outside %s", p, r.root)
	}
	return filepath.ToSlash(rel), nil
}

func (r *fakeRemote) Run(ctx context.Context,
	run RemoteRun) (int, []byte, error) {
	r.args, r.last, r.runs = run.Args, run, r.runs+1
	_, _ = io.WriteString(run.Stdout, r.stdout)
	_, _ = io.WriteString(run.Stderr, r.stderr)
	if r.cancel != nil {
		r.cancel()
		return -1, nil, ctx.Err()
	}
	if !run.Report {
		return r.code, nil, r.err
	}
	return r.code, []byte(r.report), r.err
}

// remoteProject returns a project with the file tests/01.s/01.a.hurl and its
// vars.env, and the path of the file.
func remoteProject(t *testing.T) (root, file string) {
	root = t.TempDir()
	file = filepath.Join(root, "tests", "01.s", "01.a.hurl")
	writeFile(t, file, "GET http://{{host}}\n")
	writeFile(t, filepath.Join(root, "tests", "01.s", "vars.env"), "host=x\n")
	return root, file
}

// terminal makes stderr a terminal, or not, for the test.
func terminal(t *testing.T, is bool) {
	t.Helper()
	old := stderrIsTerminal
	stderrIsTerminal = func() bool { return is }
	t.Cleanup(func() { stderrIsTerminal = old })
}

// TestRun_RemoteArgs: hurl gets the paths as the remote sees them and the
// options as a local hurl gets them; the report is the remote's.
func TestRun_RemoteArgs(t *testing.T) {
	terminal(t, false)
	root, file := remoteProject(t)
	overlay := filepath.Join(root, "tests", "vars.ci.env")
	writeFile(t, overlay, "host=ci\n")
	missing := filepath.Join(root, "tests", "nope.env")
	tests := []struct {
		name string
		opts Options
		want []string
	}{
		{
			name: "default vars.env",
			opts: Options{Mode: ModeTest},
			want: []string{"--test", "--jobs", "1", "tests/01.s/01.a.hurl",
				"--variables-file", "tests/01.s/vars.env"},
		},
		{
			name: "vars files stack, variables, report",
			opts: Options{
				Mode: ModeReport, ReportDir: filepath.Join(root, "report"),
				VarFiles:  []string{filepath.Join(root, "tests", "01.s", "vars.env"), missing, overlay},
				ExtraVars: []string{"host=app:8080"},
				ToEntry:   2, IgnoreAsserts: true, VeryVerbose: true,
				Variant: "locale=en",
			},
			want: []string{"--test", "--jobs", "1", "--no-assert", "--very-verbose", "--to-entry", "2",
				"tests/01.s/01.a.hurl",
				"--variables-file", "tests/01.s/vars.env",
				"--variables-file", "tests/vars.ci.env",
				"--variable", "host=app:8080"},
		},
		{
			name: "verbose",
			opts: Options{Mode: ModeVerbose, VarFiles: []string{missing}},
			want: []string{"--test", "--jobs", "1", "--verbose",
				"tests/01.s/01.a.hurl"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeRemote{root: root}
			tt.opts.Remote = r
			ok, err := Run(context.Background(), file, tt.opts, nil)
			if !ok || err != nil {
				t.Fatalf("Run = %v, %v; want true, nil", ok, err)
			}
			if !slices.Equal(r.args, tt.want) {
				t.Errorf("args:\n got %q\nwant %q", r.args, tt.want)
			}
			if r.last.Report != (tt.opts.Mode == ModeReport) ||
				r.last.Variant != tt.opts.Variant {
				t.Errorf("run %+v of %+v", r.last, tt.opts)
			}
		})
	}
}

// TestRun_RemoteColor: hurl in a stand colors its output when the stderr of
// stend is a terminal and NO_COLOR is not set, as a local hurl does.
func TestRun_RemoteColor(t *testing.T) {
	root, file := remoteProject(t)
	t.Setenv("NO_COLOR", "")
	tests := []struct {
		name     string
		terminal bool
		noColor  string
		color    bool
	}{
		{name: "terminal", terminal: true, color: true},
		{name: "terminal with NO_COLOR", terminal: true, noColor: "1"},
		{name: "no terminal"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			terminal(t, tt.terminal)
			t.Setenv("NO_COLOR", tt.noColor)
			r := &fakeRemote{root: root}
			if _, err := Run(context.Background(), file,
				Options{Remote: r}, nil); err != nil {
				t.Fatal(err)
			}
			want := []string{"--test", "--jobs", "1", "tests/01.s/01.a.hurl",
				"--variables-file", "tests/01.s/vars.env"}
			if tt.color {
				want = append([]string{"--color"}, want...)
			}
			if !slices.Equal(r.args, want) {
				t.Errorf("args:\n got %q\nwant %q", r.args, want)
			}
		})
	}
}

// TestRun_RemotePaths: a file the remote does not see stops the run before
// hurl starts.
func TestRun_RemotePaths(t *testing.T) {
	root, file := remoteProject(t)
	outside := filepath.Join(t.TempDir(), "vars.env")
	writeFile(t, outside, "host=x\n")
	tests := []struct {
		name string
		file string
		opts Options
		want string
	}{
		{
			name: "file", file: filepath.Join(t.TempDir(), "a.hurl"),
			want: "a.hurl is outside " + root,
		},
		{
			name: "vars file", file: file,
			opts: Options{VarFiles: []string{outside}},
			want: "vars.env is outside " + root,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeRemote{root: root}
			tt.opts.Remote = r
			ok, err := Run(context.Background(), tt.file, tt.opts, nil)
			if ok || err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Run = %v, %v; want false and %q", ok, err, tt.want)
			}
			if r.runs != 0 {
				t.Errorf("hurl ran")
			}
		})
	}
}

// TestRunFile_Remote: exit code 0 passes, any other fails, and a hurl that
// could not run is an error; the asserts and requests are those of the
// report of the run, when there is one.
func TestRunFile_Remote(t *testing.T) {
	root, file := remoteProject(t)
	boom := errors.New("sidecar not running")
	const passed = `[{"filename": "tests/01.s/01.a.hurl", "success": true,
		"time": 42000, "entries": [{"index": 1, "asserts": [{"success": true}]}]}]`
	failed := strings.Replace(passed, "[{\"success\": true}]",
		"[{\"success\": true}, {\"success\": false}]", 1)
	tests := []struct {
		name   string
		mode   Mode
		code   int
		err    error
		report string
		want   Outcome // without TimeMS, but for that of the report
	}{
		{name: "passed", want: Outcome{OK: true}},
		{name: "asserts failed", code: 4},
		{name: "runtime error", code: 3},
		{name: "could not run", code: -1, err: boom},
		{name: "report", mode: ModeReport, report: passed,
			want: Outcome{OK: true, TimeMS: 42000, AssertsOK: 1,
				AssertsTotal: 1, Requests: 1, Counted: true}},
		{name: "report of a failure", mode: ModeReport, code: 4,
			report: failed, want: Outcome{TimeMS: 42000, AssertsOK: 1,
				AssertsTotal: 2, Requests: 1, Counted: true}},
		{name: "file hurl cannot parse", mode: ModeReport, code: 2},
		{name: "report cut short", mode: ModeReport, report: passed[:20],
			want: Outcome{OK: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeRemote{root: root, code: tt.code, err: tt.err,
				report: tt.report}
			got, err := RunFile(t.Context(), file, Options{Mode: tt.mode,
				Remote: r})
			if !errors.Is(err, tt.err) {
				t.Fatalf("RunFile = %v, want %v", err, tt.err)
			}
			if !tt.want.Counted {
				got.TimeMS = 0 // what this run took
			}
			if got != tt.want {
				t.Errorf("RunFile = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestRun_RemoteLines: a run in a stand writes to the terminal; a callback
// of lines is an error, and hurl does not run.
func TestRun_RemoteLines(t *testing.T) {
	root, file := remoteProject(t)
	r := &fakeRemote{root: root}
	ok, err := Run(context.Background(), file, Options{Remote: r},
		func(string) {})
	if ok || !errors.Is(err, errRemoteLines) {
		t.Fatalf("Run = %v, %v; want false, %v", ok, err, errRemoteLines)
	}
	if r.args != nil {
		t.Errorf("hurl ran with %q", r.args)
	}
}

// TestRun_RemoteCancel: a run stopped by its context fails without an error,
// as a local hurl killed by it; a hurl that could not be stopped is an error.
func TestRun_RemoteCancel(t *testing.T) {
	root, file := remoteProject(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &fakeRemote{root: root, cancel: cancel}
	ok, err := Run(ctx, file, Options{Mode: ModeReport, Remote: r}, nil)
	if ok || err != nil {
		t.Fatalf("Run = %v, %v; want false, nil", ok, err)
	}

	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	cancel()
	stuck := errors.New("stop hurl: exit status 1")
	r = &fakeRemote{root: root, code: -1, err: stuck}
	ok, err = Run(ctx, file, Options{Remote: r}, nil)
	if ok || !errors.Is(err, stuck) {
		t.Fatalf("Run = %v, %v; want false, %v", ok, err, stuck)
	}

	// a run that ended before its context did
	r = &fakeRemote{root: root}
	ok, err = Run(ctx, file, Options{Mode: ModeReport, Remote: r}, nil)
	if !ok || err != nil {
		t.Fatalf("Run = %v, %v; want true, nil", ok, err)
	}
}

// TestRun_Local: without a Remote the hurl of this machine runs, as before.
func TestRun_Local(t *testing.T) {
	root, file := remoteProject(t)
	bin := t.TempDir()
	argsFile := filepath.Join(root, "args")
	writeFile(t, filepath.Join(bin, "hurl"), "#!/bin/sh\n"+
		"printf '%s\\n' \"$@\" >"+argsFile+"\n"+
		"echo out; echo err >&2\nexit \"$FAKE_HURL_CODE\"\n")
	if err := os.Chmod(filepath.Join(bin, "hurl"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, tt := range []struct {
		code   string
		wantOK bool
	}{{"0", true}, {"4", false}} {
		t.Setenv("FAKE_HURL_CODE", tt.code)
		var lines []string
		var mu sync.Mutex
		ok, err := Run(context.Background(), file, Options{Mode: ModeTest},
			func(l string) { mu.Lock(); lines = append(lines, l); mu.Unlock() })
		if ok != tt.wantOK || err != nil {
			t.Fatalf("exit %s: Run = %v, %v; want %v, nil", tt.code, ok, err, tt.wantOK)
		}
		slices.Sort(lines)
		if !slices.Equal(lines, []string{"err", "out"}) {
			t.Errorf("exit %s: lines %q", tt.code, lines)
		}
	}
	data, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join(buildArgs(file, Options{Mode: ModeTest}), "\n") + "\n"
	if string(data) != want {
		t.Errorf("hurl args:\n got %q\nwant %q", data, want)
	}

	// report directory made before hurl starts
	report := filepath.Join(root, "out", "report")
	t.Setenv("FAKE_HURL_CODE", "0")
	opts := Options{Mode: ModeReport, ReportDir: report}
	if _, err := Run(context.Background(), file, opts, nil); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(report); err != nil || !fi.IsDir() {
		t.Errorf("report directory not made: %v", err)
	}

	t.Setenv("PATH", t.TempDir())
	if ok, err := Run(context.Background(), file, Options{}, nil); ok ||
		!errors.Is(err, exec.ErrNotFound) {
		t.Errorf("Run without hurl = %v, %v; want false, not found", ok, err)
	}
}

// TestRun_LocalLines: a callback gets the lines of stdout and stderr one at a
// time, so it needs no lock of its own (go test -race tells).
func TestRun_LocalLines(t *testing.T) {
	bin := t.TempDir()
	writeFile(t, filepath.Join(bin, "hurl"), "#!/bin/sh\n"+
		"for i in 1 2 3 4 5 6 7 8 9; do echo out; echo err >&2; done\n")
	if err := os.Chmod(filepath.Join(bin, "hurl"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var lines []string
	ok, err := Run(t.Context(), "a.hurl", Options{},
		func(l string) { lines = append(lines, l) })
	if !ok || err != nil {
		t.Fatalf("Run = %v, %v; want true, nil", ok, err)
	}
	if len(lines) != 18 {
		t.Errorf("got %d lines %q, want 18", len(lines), lines)
	}
}

// TestRun_LocalLongLine: a line over maxLine comes cut, and hurl, which writes
// on, is read to its end.
func TestRun_LocalLongLine(t *testing.T) {
	bin := t.TempDir()
	out := filepath.Join(bin, "out")
	writeFile(t, out, strings.Repeat("x", 2<<20)+"\nafter\n"+
		strings.Repeat("y", 2<<20))
	writeFile(t, filepath.Join(bin, "hurl"), "#!/bin/sh\nexec cat '"+out+"'\n")
	if err := os.Chmod(filepath.Join(bin, "hurl"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var lines []string
	ok, err := Run(ctx, "a.hurl", Options{},
		func(l string) { lines = append(lines, l) })
	if !ok || err != nil || ctx.Err() != nil {
		t.Fatalf("Run = %v, %v, context %v; want true, nil, nil", ok, err,
			ctx.Err())
	}
	const mark = " ... (cut, the line has 2097152 bytes)"
	want := []string{strings.Repeat("x", 1<<20) + mark, "after",
		strings.Repeat("y", 1<<20) + mark}
	if !slices.Equal(lines, want) {
		t.Errorf("got %d lines, want the first MiB of x, after, that of y",
			len(lines))
		for _, l := range lines {
			t.Logf("%d bytes, ends with %q", len(l), l[max(0, len(l)-50):])
		}
	}
}

// TestColored: NO_COLOR keeps the output of a remote hurl plain.
func TestColored(t *testing.T) {
	terminal(t, true)
	t.Setenv("NO_COLOR", "1")
	if colored() {
		t.Errorf("colored with NO_COLOR")
	}
}

// TestDiscover_Brackets: the path of a project is a name, not a pattern.
func TestDiscover_Brackets(t *testing.T) {
	for _, name := range []string{"a[b]", "a[b", "a*"} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), name)
			file := filepath.Join(root, "tests", "01.[x]", "01.a.hurl")
			writeFile(t, file, "")
			col, err := Discover(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(col.Suites) != 1 || !slices.Equal(col.Suites[0].Files, []string{file}) {
				t.Errorf("suites %+v, want one with %s", col.Suites, file)
			}
		})
	}
}

// TestDiscover_Unreadable: a suite that cannot be read is an error, not a suite
// less; the UI still gets the others.
func TestDiscover_Unreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any directory")
	}
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "tests", "01.a", "01.a.hurl"), "")
	closed := filepath.Join(root, "tests", "02.b")
	if err := os.Mkdir(closed, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
	col, err := Discover(root)
	if err == nil || !strings.Contains(err.Error(), "02.b") {
		t.Errorf("Discover() error = %v, want one that names 02.b", err)
	}
	if col == nil || len(col.Suites) != 1 {
		t.Errorf("Discover() = %+v, want the suite 01.a", col)
	}
}

func TestCollection_Outside(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{
		"tests/00.top.hurl", "tests/01.a/01.a.hurl", "tests/01.a/deep/02.b.hurl",
		"tests/04.group/sub/01.nested.hurl", "tests/09.skip/sub/01.x.hurl",
		"shared/05.linked/01.l.hurl",
	} {
		writeFile(t, filepath.Join(root, name), "")
	}
	writeFile(t, filepath.Join(root, "tests", ".suiteignore"), "09.skip\n")
	err := os.Symlink("../shared/05.linked", filepath.Join(root, "tests", "05.linked"))
	if err != nil {
		t.Fatal(err)
	}
	outside := func() []string {
		t.Helper()
		col, err := Discover(root)
		if err != nil {
			t.Fatal(err)
		}
		got, err := col.Outside()
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	want := []string{"tests/00.top.hurl", "tests/01.a/deep/02.b.hurl",
		"tests/04.group/sub/01.nested.hurl", "tests/05.linked"}
	if got := outside(); !slices.Equal(got, want) {
		t.Errorf("outside the suites %q, want %q", got, want)
	}
	writeFile(t, filepath.Join(root, "tests", "suite.list"), "01.a\n")
	if got := outside(); len(got) != 0 {
		t.Errorf("with suite.list %q, want none: it says what runs", got)
	}
}
