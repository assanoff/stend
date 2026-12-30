package cli

import (
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/history"
)

// onlyFiles are the suites of the tests of --only: each has resets of its
// own, 03.m a matrix, and .suiteignore leaves 09.x out.
var onlyFiles = map[string]string{
	"01.s/01.a.hurl":   "",
	"01.s/suite.conf":  "before = none\n",
	"02.t/01.a.hurl":   "",
	"02.t/02.b.hurl":   "",
	"02.t/03.bad.hurl": "",
	"02.t/suite.conf": "before = truncate:orders\n" +
		"between = truncate-restart:items\n",
	"03.m/01.a.hurl": "",
	"03.m/suite.conf": "before = truncate:prices\n" +
		"[matrix]\nlocale = en, kk\n",
	"09.x/01.a.hurl": "",
	".suiteignore":   "09.x\n",
}

// TestSuite_Only: --only runs the suites and files it names in the order of
// the project, with the resets and the matrix of a full run, and the run of
// the history has the totals of what ran.
func TestSuite_Only(t *testing.T) {
	const (
		before  = "truncate orders"
		between = "truncate-restart items"
		a       = "hurl tests/02.t/01.a.hurl"
		b       = "hurl tests/02.t/02.b.hurl"
		bad     = "hurl tests/02.t/03.bad.hurl"
	)
	whole := []string{before, a, between, b, between, bad}
	matrix := []string{"truncate prices", "hurl tests/03.m/01.a.hurl locale=en",
		"truncate prices", "hurl tests/03.m/01.a.hurl locale=kk"}
	tests := []struct {
		name           string
		only           []string
		suites         string
		events         []string
		passed, failed int
	}{
		{name: "suite", only: []string{"02.t"}, suites: "[02.t]",
			events: whole, passed: 2, failed: 1},
		{name: "suites out of order", only: []string{"tests/03.m/", "02.t"},
			suites: "[02.t 03.m]", events: slices.Concat(whole, matrix),
			passed: 4, failed: 1},
		{name: "file", only: []string{"02.t/02.b.hurl"}, suites: "[02.t]",
			events: []string{before, b}, passed: 1},
		{name: "files out of order",
			only: []string{"tests/02.t/03.bad.hurl", "02.t/01.a.hurl",
				"02.t/01.a.hurl"},
			suites: "[02.t]", events: []string{before, a, between, bad},
			passed: 1, failed: 1},
		{name: "file and its suite", only: []string{"02.t/02.b.hurl", "02.t"},
			suites: "[02.t]", events: whole, passed: 2, failed: 1},
		{name: "file with a matrix", only: []string{"03.m/01.a.hurl"},
			suites: "[03.m]", events: matrix, passed: 2},
	}
	for _, bed := range testbeds {
		for _, tt := range tests {
			t.Run(bed.name+"/"+tt.name, func(t *testing.T) {
				ev := newEvents(t)
				srv := newSidecar(t, ev, http.StatusOK)
				root := t.TempDir()
				writeTests(t, root, onlyFiles)
				tb := bed.new(t, root, ev, srv)
				home := bedHome(t, tb)
				tb.open(t, "")
				c := &suiteCommand{URL: tb.url, Only: tt.only}

				err := c.run(t.Context(), tb.tg)

				if (err != nil) != (tt.failed > 0) {
					t.Errorf("err = %v, want %d failed", err, tt.failed)
				}
				if got := ev.list(t, tb.tg.root); !slices.Equal(got,
					tt.events) {
					t.Errorf("events %q, want %q", got, tt.events)
				}
				total := tt.passed + tt.failed
				want := fmt.Sprintf("SUITE: passed=%d failed=%d (files=%d)\n",
					tt.passed, tt.failed, total)
				if got := tb.out.String(); got != want {
					t.Errorf("stdout %q, want %q", got, want)
				}
				if line := "[INFO] Suites: " + tt.suites + "\n"; !strings.
					Contains(tb.err.String(), line) {
					t.Errorf("stderr has no %q:\n%s", line, tb.err)
				}
				r := onlyRun(t, home)
				if r.Total != total || r.Passed != tt.passed ||
					r.Failed != tt.failed {
					t.Errorf("run: total %d, passed %d, failed %d, want %d, "+
						"%d, %d", r.Total, r.Passed, r.Failed, total,
						tt.passed, tt.failed)
				}
			})
		}
	}
}

// TestOnly_Unknown: a value that names no suite and no file of one is an
// error that lists the suites; nothing runs and nothing is recorded.
func TestOnly_Unknown(t *testing.T) {
	const suites = "; the suites are 01.s, 02.t, 03.m"
	const missing = "no such suite or .hurl file of a suite" + suites
	tests := []struct{ only, want string }{
		{"nope", "--only nope: " + missing},
		{"02.t/09.z.hurl", "--only 02.t/09.z.hurl: " + missing},
		{"02.t/suite.conf", "--only 02.t/suite.conf: " + missing},
		{"", "--only : " + missing},
		{"09.x", "--only 09.x: not in a suite of the project, which " +
			"tests/suite.list and tests/.suiteignore choose (stend run " +
			"runs it, without resets)" + suites},
	}
	srv, path := fakeStend(t)
	root := t.TempDir()
	writeTests(t, root, onlyFiles)
	for _, tt := range tests {
		t.Run(tt.only, func(t *testing.T) {
			home := t.TempDir()
			r := runStend(t, root, []string{path, "STEND_HOME=" + home},
				"suite", "--url", srv.URL, "--only", "01.s", "--only", tt.only)
			if r.code != 1 || r.stdout != "" ||
				!strings.HasPrefix(r.stderr, tt.want+"\n") {
				t.Errorf("exit %d\nstdout:\n%s\nstderr:\n%s\nwant 1 and %s",
					r.code, r.stdout, r.stderr, tt.want)
			}
			if got := runs(t, home); len(got) != 0 {
				t.Errorf("runs %+v, want none", got)
			}
			if got := srv.posted(); len(got) != 0 {
				t.Errorf("progress %+v, want none", got)
			}
		})
	}
}

// TestExecute_Only: the flags on the command line, --only more than once.
func TestExecute_Only(t *testing.T) {
	srv, path := fakeStend(t)
	root, home := t.TempDir(), t.TempDir()
	writeTests(t, root, onlyFiles)
	r := runStend(t, root, []string{path, "STEND_HOME=" + home}, "suite",
		"--url", srv.URL, "--only", "03.m", "--only", "01.s")
	if want := "ran 01.a.hurl\nran 01.a.hurl\nran 01.a.hurl\n" +
		"SUITE: passed=3 failed=0 (files=3)\n"; r.code != 0 ||
		r.stdout != want {
		t.Errorf("exit %d, stdout:\n%s\nwant 0 and:\n%s\nstderr:\n%s", r.code,
			r.stdout, want, r.stderr)
	}
	if run := onlyRun(t, home); run.Status != history.Passed ||
		run.Total != 3 {
		t.Errorf("run %+v, want 3 files passed", run)
	}
}

// TestTest_Only: stend test uses no more copies than --only names suites,
// and starts no stand for a value that is not there.
func TestTest_Only(t *testing.T) {
	names := []string{"01.s", "02.s", "03.s", "04.s"}
	tests := []struct {
		name   string
		only   []string
		copies int
		files  int
	}{
		{"fewer suites than copies", []string{"04.s", "02.s"}, 2, 4},
		{"one suite", []string{"03.s"}, 1, 2},
		{"files of one suite", []string{"03.s/01.a.hurl", "03.s/02.b.hurl"},
			1, 2},
		{"unknown", []string{"01.s", "nope"}, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tc := newParallelCase(t, standManifest, noReset(names...))
			c := parallelTest(4)
			c.Only = tt.only
			out, _, err := tc.run(t, c)
			if (err != nil) != (tt.copies == 0) {
				t.Fatalf("err = %v", err)
			}
			if got := len(tc.calls("Provision")); got != tt.copies {
				t.Errorf("%d stands, want %d", got, tt.copies)
			}
			if got := tc.started(); len(got) != tt.files {
				t.Errorf("ran files of %q, want %d files", got, tt.files)
			}
			if tt.copies == 0 {
				if len(tc.d.calls) != 0 || len(runs(t, tc.tb.s.Home)) != 0 {
					t.Errorf("calls %q, want none and no run", tc.d.calls)
				}
				return
			}
			if want := fmt.Sprintf("SUITE: passed=%d failed=0 (files=%[1]d)\n",
				tt.files); !strings.Contains(out, want) {
				t.Errorf("stdout has no %q:\n%s", want, out)
			}
			if r := onlyRun(t, tc.tb.s.Home); r.Total != tt.files ||
				r.Passed != tt.files {
				t.Errorf("run %+v, want %d files passed", r, tt.files)
			}
		})
	}
}

// TestVars_Precedence: --vars replaces vars.env of the suite, a later file
// after an earlier one, and the matrix comes after them. hurl prefers a
// --variable to a file, so of vars of the manifest it gets those the files do
// not name. So do stend suite, stend test and stend run alike.
func TestVars_Precedence(t *testing.T) {
	vars := []string{"tests/a.env", "tests/b.env"}
	const own = "--variables-file tests/01.m/vars.env --variable db=shop " +
		"--variable host=app:8080 --variable port=1 --variable locale=en"
	const given = "--variables-file tests/a.env --variables-file " +
		"tests/b.env --variable db=shop --variable locale=en"
	commands := map[string]func(tc *testCase, vars []string) error{
		"suite": func(tc *testCase, vars []string) error {
			c := &suiteCommand{Vars: vars}
			return c.run(t.Context(), tc.tb.tg)
		},
		"test": func(tc *testCase, vars []string) error {
			c := &testCommand{Vars: vars}
			return c.run(t.Context(), tc.tb.s)
		},
		"run": func(tc *testCase, vars []string) error {
			c := &runCommand{Vars: vars}
			c.Args.Path = "01.m"
			return c.run(t.Context(), tc.tb.tg)
		},
	}
	for name, run := range commands {
		for _, tt := range []struct {
			name string
			vars []string
			want string
		}{{"without", nil, own}, {"with", vars, given}} {
			t.Run(name+"/"+tt.name, func(t *testing.T) {
				tc := newTestCase(t, standManifest+
					"vars: { host: \"app:8080\", db: shop, port: \"1\" }\n",
					"01.a.hurl", "", true)
				writeTests(t, tc.root, map[string]string{
					"a.env": "# db=no\nhost=a:1\n", "b.env": "port=2\nlocale=de\n",
					filepath.Join("01.m", "01.a.hurl"): "",
					filepath.Join("01.m", "vars.env"):  "host=own:1\n",
					filepath.Join("01.m", "suite.conf"): "before = none\n" +
						"[matrix]\nlocale = en\n",
				})
				tc.tb.open(t, "")
				if err := run(tc, tt.vars); err != nil {
					t.Fatal(err)
				}
				if !slices.ContainsFunc(tc.calls("Exec"), func(c string) bool {
					return strings.HasSuffix(c, "tests/01.m/01.a.hurl "+
						tt.want)
				}) {
					t.Errorf("calls %q: want hurl with %s", tc.d.calls,
						tt.want)
				}
			})
		}
	}
}

// TestVars_Missing: a file of --vars that is not there stops stend suite,
// stend test and stend run before a run is recorded or a file runs.
func TestVars_Missing(t *testing.T) {
	const want = "--vars tests/nope.env: no such file"
	vars := []string{"tests/nope.env"}
	tc := newTestCase(t, standManifest, "01.a.hurl", "", true)
	run := &runCommand{Vars: vars}
	run.Args.Path = "01.a.hurl"
	for name, err := range map[string]error{
		"suite": (&suiteCommand{Vars: vars}).
			run(t.Context(), tc.tb.tg),
		"test": (&testCommand{Vars: vars}).
			run(t.Context(), tc.tb.s),
		"run": run.run(t.Context(), tc.tb.tg),
	} {
		if err == nil || err.Error() != want {
			t.Errorf("%s: got %v, want %q", name, err, want)
		}
	}
}

// TestSuite_ListTypo: a suite of tests/suite.list without files stops the run:
// its tests were renamed, and would not run any more.
func TestSuite_ListTypo(t *testing.T) {
	srv, path := fakeStend(t)
	root := t.TempDir()
	writeTests(t, root, map[string]string{"01.s/01.a.hurl": "",
		"01.s/suite.conf": "before = none\n", "suite.list": "01.s\n02.typo\n"})
	r := runStend(t, root, []string{path, "STEND_HOME=" + t.TempDir()},
		"suite", "--url", srv.URL)
	const want = "tests/suite.list: 02.typo: no *.hurl files in "
	if r.code != 1 || r.stdout != "" || !strings.Contains(r.stderr, want) {
		t.Errorf("exit %d\nstdout:\n%s\nstderr:\n%s\nwant 1 and %s", r.code,
			r.stdout, r.stderr, want)
	}
}

// TestConfMistake: a suite.conf that is not understood stops stend suite and
// stend run before anything runs: the typo is of the line that asks for no
// reset.
func TestConfMistake(t *testing.T) {
	srv, path := fakeStend(t)
	root := t.TempDir()
	writeTests(t, root, map[string]string{"01.s/01.a.hurl": "",
		"01.s/suite.conf": "befor = none\n"})
	const want = `suite 01.s: suite.conf:1: unknown key "befor"`
	for _, args := range [][]string{
		{"suite", "--url", srv.URL}, {"suite", "--url", srv.URL, "--only", "01.s"},
		{"run", "01.s"},
	} {
		r := runStend(t, root, []string{path, "STEND_HOME=" + t.TempDir()}, args...)
		if r.code != 1 || r.stdout != "" || !strings.Contains(r.stderr, want) ||
			strings.Contains(r.stderr, "Running") {
			t.Errorf("%q: exit %d\nstdout:\n%s\nstderr:\n%s\nwant 1 and %s",
				args, r.code, r.stdout, r.stderr, want)
		}
	}
}

// TestSuite_WarnsOfTestsOutside: a run of all suites names the tests that are in
// none, a run of a part does not.
func TestSuite_WarnsOfTestsOutside(t *testing.T) {
	files := map[string]string{"01.s/01.a.hurl": "",
		"01.s/suite.conf": "before = none\n", "00.top.hurl": ""}
	for i := range maxOutside + 1 {
		files[fmt.Sprintf("02.g/sub/%02d.hurl", i)] = ""
	}
	for _, only := range [][]string{nil, {"01.s"}} {
		ev := newEvents(t)
		srv := newSidecar(t, ev, http.StatusOK)
		root := t.TempDir()
		writeTests(t, root, files)
		tb := testbeds[0].new(t, root, ev, srv)
		bedHome(t, tb)
		tb.open(t, "")
		c := &suiteCommand{URL: tb.url, Only: only}
		if err := c.run(t.Context(), tb.tg); err != nil {
			t.Fatal(err)
		}
		const want = "[WARN] in no suite, so not run: tests/00.top.hurl, " +
			"tests/02.g/sub/00.hurl, "
		got := tb.err.String()
		if strings.Contains(got, want) != (only == nil) ||
			strings.Contains(got, " and 2 more (") != (only == nil) {
			t.Errorf("--only %q: stderr\n%s\nwant the warning only of a full run",
				only, got)
		}
	}
}
