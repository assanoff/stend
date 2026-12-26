package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/coverage"
	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/manifest"
	"github.com/assanoff/stend/internal/version"
)

// TestMain gives the tests a home directory of stend of their own, so that
// the runs they make are recorded there and never in the real one; the
// stend that runStend starts has the home its test gives it.
func TestMain(m *testing.M) {
	if os.Getenv("STEND_TEST_EXECUTE") == "1" {
		os.Exit(m.Run())
	}
	home, err := os.MkdirTemp("", "stend-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Setenv("STEND_HOME", home)
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// bedHome gives the testbed tb a home directory of stend of its own, the
// home of its stands with a manifest, and returns it.
func bedHome(t *testing.T, tb *testbed) string {
	t.Helper()
	home := t.TempDir()
	if tb.s != nil {
		home = tb.s.Home
	}
	t.Setenv("STEND_HOME", home)
	return home
}

// openHistory opens the history in home until the end of the test.
func openHistory(t *testing.T, home string) *history.Store {
	t.Helper()
	s, err := history.Open(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// runs returns the runs of the history in home, newest first, each with
// its results.
func runs(t *testing.T, home string) []history.Run {
	t.Helper()
	s := openHistory(t, home)
	list, err := s.Runs(t.Context(), history.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range list {
		if list[i], err = s.Run(t.Context(), r.ID); err != nil {
			t.Fatal(err)
		}
	}
	return list
}

// onlyRun returns the run of the history in home, which holds one.
func onlyRun(t *testing.T, home string) history.Run {
	t.Helper()
	list := runs(t, home)
	if len(list) != 1 {
		t.Fatalf("%d runs in the history, want 1: %+v", len(list), list)
	}
	return list[0]
}

// results returns the results of r, one a line: the file, the test id,
// the variant and whether it passed.
func results(r history.Run) []string {
	var out []string
	for _, res := range r.Results {
		out = append(out, fmt.Sprintf("%d %s %s [%s] %v", res.Seq, res.File,
			res.TestID, res.Variant, res.OK))
	}
	return out
}

// TestRecord_Suites: a run of stend suite is recorded by both stands: its
// project, stand and inputs, the result of every file in every matrix
// variant in order, its counts and its end; the stend page gets the run
// under the same id.
func TestRecord_Suites(t *testing.T) {
	for _, bed := range testbeds {
		t.Run(bed.name, func(t *testing.T) {
			ev := newEvents(t)
			srv := newSidecar(t, ev, http.StatusOK)
			root := filepath.Join(t.TempDir(), "orders-api")
			writeTests(t, root, map[string]string{
				"01.m/01.a.hurl":   "",
				"01.m/02.bad.hurl": "",
				"01.m/suite.conf":  "before = none\n[matrix]\nlocale = en, kk\n",
				"02.p/01.a.hurl":   "",
				"02.p/suite.conf":  "before = none\n",
			})
			tb := bed.new(t, root, ev, srv)
			home := bedHome(t, tb)
			tb.open(t, "")
			began := time.Now()

			err := (&suiteCommand{clientOpts: clientOpts{URL: tb.url}}).
				run(context.Background(), tb.tg)

			if err == nil || err.Error() != "2 file(s) failed" {
				t.Fatalf("err = %v, want 2 file(s) failed", err)
			}
			r := onlyRun(t, home)
			want := []string{
				"1 tests/01.m/01.a.hurl m/a[locale=en] [locale=en] true",
				"2 tests/01.m/02.bad.hurl m/bad[locale=en] [locale=en] false",
				"3 tests/01.m/01.a.hurl m/a[locale=kk] [locale=kk] true",
				"4 tests/01.m/02.bad.hurl m/bad[locale=kk] [locale=kk] false",
				"5 tests/02.p/01.a.hurl p/a [] true",
			}
			if got := results(r); !slices.Equal(got, want) {
				t.Errorf("results:\n%s\nwant:\n%s", strings.Join(got, "\n"),
					strings.Join(want, "\n"))
			}
			if r.Status != history.Failed || r.Error != "" || r.Total != 5 ||
				r.Passed != 3 || r.Failed != 2 {
				t.Errorf("run %s, error %q, total %d, passed %d, failed %d; "+
					"want failed, no error, 5, 3, 2", r.Status, r.Error,
					r.Total, r.Passed, r.Failed)
			}
			project, stand, hasManifest := "orders-api", "", false
			if tb.s != nil {
				stand, hasManifest = "stend-orders-api", true
			}
			if r.Project != project || r.Dir != root || r.Stand != stand ||
				r.Name != "" {
				t.Errorf("run of %s in %s on %q (%q), want %s in %s on %q",
					r.Project, r.Dir, r.Stand, r.Name, project, root, stand)
			}
			if r.Trigger != history.TriggerCLI || r.PID != os.Getpid() ||
				r.StendVersion != version.String() || r.Revision != "" ||
				r.Dirty {
				t.Errorf("run %+v: want a run of the CLI by this process, "+
					"this version, outside git", r)
			}
			if r.StartedAt.Before(began.Truncate(time.Millisecond)) ||
				r.FinishedAt.Before(r.StartedAt) {
				t.Errorf("started %v, finished %v", r.StartedAt, r.FinishedAt)
			}
			if p := srv.progress(); len(p) == 0 || p[0].Run != r.ID {
				t.Errorf("progress %+v: want the run %s", p, r.ID)
			}
			s := openHistory(t, home)
			projects, err := s.Projects(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(projects) != 1 || projects[0].Name != project ||
				projects[0].Dir != root ||
				projects[0].Manifest != hasManifest {
				t.Errorf("projects %+v, want %s in %s", projects, project,
					root)
			}
			envs, err := s.Envs(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if stand == "" && len(envs) != 0 ||
				stand != "" && (len(envs) != 1 || envs[0].ID != stand ||
					envs[0].Dir != root) {
				t.Errorf("envs %+v, want %q", envs, stand)
			}
		})
	}
}

// printingHurl is a hurl that says what it runs on stdout and stderr, writes
// an index.html into the directory of --report-html, and fails a file
// named *bad*.hurl.
const printingHurl = `#!/bin/sh
report= file= prev=
for a; do
	case "$prev" in --report-html) report=$a ;; esac
	case "$a" in *.hurl) file=${a##*/} ;; esac
	prev=$a
done
echo "ran $file"
echo "progress of $file" >&2
if [ -n "$report" ]; then
	mkdir -p "$report" && echo "<html>$file</html>" >"$report/index.html"
fi
case "$file" in *bad*) exit 4 ;; esac
exit 0
`

// standDocker is a docker of a stand that is up, whose sidecar's API is
// published on the port %d of this machine: hurl in the sidecar says what
// it runs, on stderr for a run with a report as stend asks it to, and fails
// a file named *bad.hurl; $STEND_TEST_ROOT started the stand.
const standDocker = `#!/bin/sh
case " $* " in
*" exec "*" hurl "*)
	case " $* " in
	*" --report-json "*) echo "ran in the sidecar" >&2 ;;
	*) echo "ran in the sidecar" ;;
	esac
	echo "progress in the sidecar" >&2
	case " $* " in *bad.hurl*) exit 4 ;; esac ;;
*" compose "*" ps "*)
	echo '{"ID": "a1", "Service": "app", "State": "running"}'
	echo '{"ID": "s1", "Service": "stend", "State": "running", "Health": "healthy", ` +
	`"Publishers": [{"URL": "127.0.0.1", "TargetPort": 8081, ` +
	`"PublishedPort": %d, "Protocol": "tcp"}]}' ;;
" ps "*) printf 'true\t%%s\n' "$STEND_TEST_ROOT" ;;
esac
exit 0
`

// fakeBin writes the programs of files, name to script, into a directory
// of their own and returns it.
func fakeBin(t *testing.T, files map[string]string) string {
	t.Helper()
	bin := t.TempDir()
	for name, body := range files {
		err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755)
		if err != nil {
			t.Fatal(err)
		}
	}
	return bin
}

// fakeStend returns a stend that takes the progress of runs, and the
// PATH of the processes of stend, with the hurl and the docker of a stand
// that is up, whose sidecar is that stend (see printingHurl and
// standDocker).
func fakeStend(t *testing.T) (srv *stend, path string) {
	t.Helper()
	srv = newStend(t, http.StatusNoContent, http.StatusOK)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	bin := fakeBin(t, map[string]string{
		"hurl":   printingHurl,
		"docker": fmt.Sprintf(standDocker, port),
	})
	return srv, "PATH=" + bin + string(os.PathListSeparator) +
		os.Getenv("PATH")
}

// TestRecord_SameOutput: stend suite prints the same stdout and stderr
// and exits with the same code with the history as with STEND_HISTORY=0,
// with and without a manifest, with one that STEND_MANIFEST=0 turns off,
// passed or failed, with and without --report, records its run and writes
// nothing more in the project; a home where the history cannot be written
// adds one warning, and nothing else changes.
func TestRecord_SameOutput(t *testing.T) {
	srv, path := fakeStend(t)
	tests := []struct {
		name     string
		manifest bool
		env      []string
		fail     bool
		args     []string
		status   history.Status
		code     int
		stand    string // of the run recorded
	}{
		{name: "without a manifest", args: []string{"suite", "--url",
			srv.URL}, status: history.Passed},
		{name: "without a manifest, failed, report", fail: true,
			args:   []string{"suite", "--report", "--url", srv.URL},
			status: history.Failed, code: 1},
		{name: "with a manifest", manifest: true, args: []string{"suite"},
			status: history.Passed, stand: "stend-orders-api"},
		{name: "with a manifest, failed, report", manifest: true,
			fail: true, args: []string{"suite", "-r"},
			status: history.Failed, code: 1, stand: "stend-orders-api"},
		{name: "with a manifest turned off, failed, report",
			manifest: true, env: []string{"STEND_MANIFEST=0"}, fail: true,
			args:   []string{"suite", "--report", "--url", srv.URL},
			status: history.Failed, code: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "orders-api")
			files := map[string]string{
				"tests/01.s/01.a.hurl": "",
				"tests/01.s/suite.conf": "before = none\n[matrix]\n" +
					"locale = en, kk\n",
			}
			if tt.fail {
				files["tests/01.s/02.bad.hurl"] = ""
			}
			if tt.manifest {
				files[".stend/stend.yaml"] = minimal
				files["docker-compose.yml"] = "services: {}\n"
			}
			writeProject(t, root, files)
			run := func(home string, env ...string) result {
				env = append(env, path, "STEND_TEST_ROOT="+root,
					"STEND_HOME="+home)
				env = append(env, tt.env...)
				return runStend(t, root, env, tt.args...)
			}

			off := run(t.TempDir(), "STEND_HISTORY=0")
			tree := projectTree(t, root)
			home := t.TempDir()
			on := run(home)
			if got := projectTree(t, root); !slices.Equal(got, tree) {
				t.Errorf("the project with the history:\n%s\nwithout:\n%s",
					strings.Join(got, "\n"), strings.Join(tree, "\n"))
			}

			if off.code != tt.code || !strings.Contains(off.stdout+
				off.stderr, "ran ") {
				t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s",
					off.code, tt.code, off.stdout, off.stderr)
			}
			if on != off {
				t.Errorf("with the history: exit %d\nstdout:\n%s\nstderr:\n"+
					"%s\nwithout: exit %d\nstdout:\n%s\nstderr:\n%s", on.code,
					on.stdout, on.stderr, off.code, off.stdout, off.stderr)
			}
			r := onlyRun(t, home)
			n := 2 // two variants of a file
			if tt.fail {
				n = 4
			}
			if r.Status != tt.status || len(r.Results) != n || r.Total != n {
				t.Errorf("run %s with %d results of %d, want %s with %d",
					r.Status, len(r.Results), r.Total, tt.status, n)
			}
			if r.Stand != tt.stand || (tt.stand == "" &&
				r.Project != "orders-api") {
				t.Errorf("run of %s on %q, want orders-api on %q",
					r.Project, r.Stand, tt.stand)
			}
			report := filepath.Join(home, "runs", r.ID, "report",
				"index.html")
			if want := tt.fail && tt.stand == ""; hurl.FileExists(report) !=
				want {
				t.Errorf("report copied: %v, want %v", !want, want)
			}

			file := filepath.Join(t.TempDir(), "file")
			if err := os.WriteFile(file, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			bad := run(filepath.Join(file, "home"))

			var warns []string
			var rest strings.Builder
			for line := range strings.Lines(bad.stderr) {
				if strings.HasPrefix(line, "[WARN] history: ") {
					warns = append(warns, line)
					continue
				}
				rest.WriteString(line)
			}
			want := "[WARN] history: mkdir " + file + ": not a directory; " +
				"the run goes on unrecorded\n"
			if len(warns) != 1 || warns[0] != want {
				t.Errorf("warnings %q, want %q", warns, want)
			}
			if bad.code != off.code || bad.stdout != off.stdout ||
				rest.String() != off.stderr {
				t.Errorf("with a home that cannot be written: exit %d\n"+
					"stdout:\n%s\nstderr:\n%s", bad.code, bad.stdout,
					bad.stderr)
			}
		})
	}
}

// projectTree returns the paths of the files and directories under root,
// relative to it, in order.
func projectTree(t *testing.T, root string) []string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry,
		err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if rel != "." {
			paths = append(paths, rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

// TestRecord_Off: STEND_HISTORY=0 records nothing and writes nothing in
// the home; a value that is not a boolean is one warning, and the history
// stays off.
func TestRecord_Off(t *testing.T) {
	tests := []struct {
		value string
		warn  string
	}{
		{value: "0"},
		{value: "false"},
		{value: "off", warn: "[WARN] history: STEND_HISTORY=off: set 0 to " +
			"turn the history off, or 1; the run goes on unrecorded\n"},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			ev := newEvents(t)
			srv := newSidecar(t, ev, http.StatusOK)
			root := t.TempDir()
			writeTests(t, root, map[string]string{
				"01.s/01.a.hurl": "", "01.s/suite.conf": "before = none\n"})
			tb := manifestBed(t, root, ev, srv)
			home := bedHome(t, tb)
			t.Setenv(manifest.HistoryVar, tt.value)
			tb.open(t, "")

			err := (&suiteCommand{}).run(context.Background(), tb.tg)

			if err != nil {
				t.Fatal(err)
			}
			if entries, _ := os.ReadDir(home); len(entries) != 0 {
				t.Errorf("the home holds %s", entries[0].Name())
			}
			errOut := tb.err.String()
			warns := strings.Count(errOut, "[WARN]")
			if tt.warn == "" && warns != 0 || tt.warn != "" &&
				(warns != 1 || !strings.HasPrefix(errOut, tt.warn)) {
				t.Errorf("stderr:\n%s\nwant the warning %q", errOut, tt.warn)
			}
		})
	}
}

// TestRecord_Aborted: an error before the loop, no suites or a stand
// that is not up, and a Ctrl-C during a file end the run aborted with
// their error.
func TestRecord_Aborted(t *testing.T) {
	t.Run("no suites", func(t *testing.T) {
		ev := newEvents(t)
		srv := newSidecar(t, ev, http.StatusOK)
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, "tests"), 0o755); err != nil {
			t.Fatal(err)
		}
		tb := makeBed(t, root, ev, srv)
		home := bedHome(t, tb)
		tb.open(t, "")

		err := (&suiteCommand{}).run(context.Background(), tb.tg)

		want := "no suites found under " + tb.tg.root + "/tests/"
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %s", err, want)
		}
		if r := onlyRun(t, home); r.Status != history.Aborted ||
			r.Error != want || r.FinishedAt.IsZero() {
			t.Errorf("run %s (%q), want aborted with %q", r.Status, r.Error,
				want)
		}
	})
	t.Run("stand not up", func(t *testing.T) {
		ev := newEvents(t)
		srv := newSidecar(t, ev, http.StatusOK)
		root := t.TempDir()
		writeTests(t, root, map[string]string{
			"01.s/01.a.hurl": "", "01.s/suite.conf": "before = none\n"})
		tb := manifestBed(t, root, ev, srv)
		tb.d.services = nil
		home := bedHome(t, tb)
		tb.open(t, "")

		err := (&suiteCommand{}).run(context.Background(), tb.tg)

		if err == nil {
			t.Fatal("a stand that is not up: no error")
		}
		if r := onlyRun(t, home); r.Status != history.Aborted ||
			r.Error != err.Error() {
			t.Errorf("run %s (%q), want aborted with %q", r.Status, r.Error,
				err)
		}
	})
	t.Run("Ctrl-C", func(t *testing.T) {
		ev := newEvents(t)
		srv := newSidecar(t, ev, http.StatusOK)
		root := t.TempDir()
		writeTests(t, root, map[string]string{
			"01.s/01.a.hurl": "", "01.s/02.b.hurl": "",
			"01.s/suite.conf": "before = none\n"})
		tb := manifestBed(t, root, ev, srv)
		home := bedHome(t, tb)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		tb.d.exec = func(_ string, cmd []string, _ environ.Stdio) int {
			if len(cmd) > 3 && cmd[3] == "hurl" {
				cancel() // Ctrl-C while hurl runs
			}
			return 0
		}
		tb.open(t, "")

		err := (&suiteCommand{}).run(ctx, tb.tg)

		want := "interrupted at " + filepath.Join(root, "tests", "01.s",
			"01.a.hurl")
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %s", err, want)
		}
		r := onlyRun(t, home)
		if r.Status != history.Aborted || r.Error != want || r.Total != 2 ||
			len(r.Results) != 0 {
			t.Errorf("run %s (%q) with %d of %d results, want aborted "+
				"with %q and none of 2", r.Status, r.Error, len(r.Results),
				r.Total, want)
		}
	})
	// The copy of a report would hold up the exit after a Ctrl-C.
	t.Run("Ctrl-C after a file with --report", func(t *testing.T) {
		ev := newEvents(t)
		srv := newSidecar(t, ev, http.StatusOK)
		root := t.TempDir()
		writeTests(t, root, map[string]string{
			"01.s/01.a.hurl": "", "01.s/02.b.hurl": "",
			"01.s/suite.conf": "before = none\n"})
		tb := manifestBed(t, root, ev, srv)
		home := bedHome(t, tb)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		stream, hurls := reportTar(t), 0
		tb.d.exec = func(_ string, cmd []string, s environ.Stdio) int {
			switch {
			case cmd[0] == "tar":
				_, _ = s.Stdout.Write(stream)
			case len(cmd) > 3 && cmd[3] == "hurl":
				if hurls++; hurls == 2 {
					cancel() // Ctrl-C while the second file runs
				}
			}
			return 0
		}
		tb.open(t, "")

		err := (&suiteCommand{suiteOpts: suiteOpts{Report: true}}).run(ctx, tb.tg)

		if err == nil || !strings.HasPrefix(err.Error(), "interrupted at ") {
			t.Fatalf("err = %v, want interrupted", err)
		}
		r := onlyRun(t, home)
		if r.Status != history.Aborted || len(r.Results) != 1 {
			t.Errorf("run %s with %d results, want aborted with 1",
				r.Status, len(r.Results))
		}
		if !hurl.FileExists(filepath.Join(tb.tg.report, "index.html")) {
			t.Fatal("the report of the first file is not written")
		}
		dir := filepath.Join(home, "runs", r.ID, "report")
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("the report is copied after a Ctrl-C: %v", err)
		}
	})
}

// TestRecord_BusyStand: a stand of a manifest with a running run of
// another process is refused, naming the run and --name, before anything
// runs; a copy of it is not. Without a manifest nothing is checked.
func TestRecord_BusyStand(t *testing.T) {
	const other = 4242 // the pid of the other run
	busy := func(t *testing.T, home, dir, stand string) history.Run {
		t.Helper()
		s := openHistory(t, home)
		p, err := s.EnsureProject(t.Context(), "orders-api", dir, stand != "")
		if err != nil {
			t.Fatal(err)
		}
		r, err := s.CreateRun(t.Context(), history.NewRun{ProjectID: p.ID,
			Dir: dir, Stand: stand, Trigger: history.TriggerCLI, PID: other})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	files := map[string]string{
		"01.s/01.a.hurl": "", "01.s/suite.conf": "before = none\n"}

	t.Run("manifest", func(t *testing.T) {
		ev := newEvents(t)
		srv := newSidecar(t, ev, http.StatusOK)
		root := t.TempDir()
		writeTests(t, root, files)
		tb := manifestBed(t, root, ev, srv)
		tb.d.services["stend-orders-api_b"] = standServices(srv.addr())
		home := bedHome(t, tb)
		r := busy(t, home, root, "stend-orders-api")
		tb.open(t, "")

		err := (&suiteCommand{}).run(context.Background(), tb.tg)

		want := "stand stend-orders-api is busy: run " + r.ID + " is " +
			"running on it (pid 4242); wait for it to end, or test a copy " +
			"of the stand with --name NAME"
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %s", err, want)
		}
		if got := ev.list(t, root); len(got) != 0 || tb.out.Len() != 0 ||
			tb.err.Len() != 0 {
			t.Errorf("events %q, stdout %q, stderr %q: want nothing run",
				got, tb.out, tb.err)
		}
		if n := len(runs(t, home)); n != 1 {
			t.Errorf("%d runs, want the busy one alone", n)
		}

		tb.open(t, "b")
		if err := (&suiteCommand{suiteOpts: suiteOpts{Name: "b"}}).run(context.Background(),
			tb.tg); err != nil {
			t.Fatalf("a copy of a busy stand: %v", err)
		}
		if got := runs(t, home)[0]; got.Stand != "stend-orders-api_b" ||
			got.Name != "b" || got.Status != history.Passed {
			t.Errorf("run on %s (%s) %s, want passed on the copy b",
				got.Stand, got.Name, got.Status)
		}
	})
	t.Run("no manifest", func(t *testing.T) {
		ev := newEvents(t)
		srv := newSidecar(t, ev, http.StatusOK)
		root := t.TempDir()
		writeTests(t, root, files)
		tb := makeBed(t, root, ev, srv)
		home := bedHome(t, tb)
		busy(t, home, root, "")
		tb.open(t, "")

		err := (&suiteCommand{clientOpts: clientOpts{URL: tb.url}}).
			run(context.Background(), tb.tg)

		if err != nil {
			t.Fatal(err)
		}
		if got := runs(t, home); len(got) != 2 ||
			got[0].Status != history.Passed {
			t.Errorf("runs %+v, want the run passed beside the other", got)
		}
	})
}

// TestRecord_Copies: the report is copied into the run's directory when
// --report made it in this run, without the coverage report, which is
// copied apart when this run built it; a run that did not build it gets
// none, though the stand has the previous one.
func TestRecord_Copies(t *testing.T) {
	ev := newEvents(t)
	srv := newSidecar(t, ev, http.StatusOK)
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/stend.yaml": minimal + "source: src\ncoverage: {}\n",
		"src/go.mod":        "module orders-api\n",
	})
	writeProject(t, filepath.Join(root, ".stend", "state", "envs", "default",
		"covdata"), map[string]string{"covmeta.1": ""})
	coverDir := filepath.Join(root, ".stend", "state", "report", "coverage")
	writeProject(t, coverDir, map[string]string{"index.html": "old"})
	writeTests(t, root, map[string]string{
		"01.s/01.a.hurl": "", "01.s/suite.conf": "before = none\n"})
	tb := manifestBed(t, root, ev, srv)
	home := bedHome(t, tb)
	stream := reportTar(t)
	tb.d.exec = func(_ string, cmd []string, s environ.Stdio) int {
		if cmd[0] == "tar" {
			_, _ = s.Stdout.Write(stream)
		}
		return 0
	}
	var buildErr error
	tb.s.buildCoverage = func(o coverage.Options) (coverage.Summary, error) {
		if buildErr != nil {
			return coverage.Summary{}, buildErr
		}
		writeProject(t, o.OutDir, map[string]string{"index.html": "new",
			"coverage.out": "mode: set\n"})
		return coverage.Summary{IndexPath: filepath.Join(o.OutDir,
			"index.html")}, nil
	}
	tb.open(t, "")

	if err := (&suiteCommand{suiteOpts: suiteOpts{Report: true}}).run(context.Background(),
		tb.tg); err != nil {
		t.Fatal(err)
	}
	first := onlyRun(t, home)
	dir := filepath.Join(home, "runs", first.ID)
	for file, want := range map[string]string{
		"report/index.html":     reportPage,
		"coverage/index.html":   "new",
		"coverage/coverage.out": "mode: set\n",
	} {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil || string(data) != want {
			t.Errorf("%s = %q, %v; want %q", file, data, err, want)
		}
	}
	if hurl.FileExists(filepath.Join(dir, "report", "coverage")) {
		t.Error("the report was copied with the coverage report")
	}

	buildErr = errors.New("boom")
	if err := (&suiteCommand{}).run(context.Background(),
		tb.tg); err != nil {
		t.Fatal(err)
	}
	second := runs(t, home)[0]
	if second.ID == first.ID || second.Status != history.Passed {
		t.Fatalf("second run %+v", second)
	}
	entries, err := os.ReadDir(filepath.Join(home, "runs"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != first.ID {
			t.Errorf("runs/%s: a run without a report nor coverage of its "+
				"own got files", e.Name())
		}
	}
}

// TestRecord_WriteFails: a write of the history that fails once the run
// has started, here the copy of its report, is one warning; the run goes
// on as it would, with the same output and error, and its end is still
// recorded.
func TestRecord_WriteFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	ev := newEvents(t)
	srv := newSidecar(t, ev, http.StatusOK)
	root := t.TempDir()
	writeTests(t, root, map[string]string{
		"01.s/01.a.hurl": "", "01.s/suite.conf": "before = none\n"})
	tb := manifestBed(t, root, ev, srv)
	home := bedHome(t, tb)
	stream := reportTar(t)
	tb.d.exec = func(_ string, cmd []string, s environ.Stdio) int {
		if cmd[0] == "tar" {
			_, _ = s.Stdout.Write(stream)
		}
		return 0
	}
	tb.open(t, "")
	if err := (&suiteCommand{suiteOpts: suiteOpts{Report: true}}).run(context.Background(),
		tb.tg); err != nil {
		t.Fatal(err)
	}
	ok := onlyRun(t, home)
	wantOut, wantErr := tb.out.String(), tb.err.String()

	runsDir := filepath.Join(home, "runs")
	tb.d.exec = func(_ string, cmd []string, s environ.Stdio) int {
		if cmd[0] == "tar" { // the report is copied once the files ran
			if err := os.Chmod(runsDir, 0o500); err != nil {
				t.Error(err)
			}
			_, _ = s.Stdout.Write(stream)
		}
		return 0
	}
	t.Cleanup(func() { _ = os.Chmod(runsDir, 0o755) })
	tb.open(t, "")
	err := (&suiteCommand{suiteOpts: suiteOpts{Report: true}}).run(context.Background(), tb.tg)

	if err != nil {
		t.Fatal(err)
	}
	var warns []string
	var rest strings.Builder
	for line := range strings.Lines(tb.err.String()) {
		if strings.HasPrefix(line, "[WARN] history: ") {
			warns = append(warns, line)
			continue
		}
		rest.WriteString(line)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "permission denied") {
		t.Errorf("warnings %q, want one of the copy", warns)
	}
	if tb.out.String() != wantOut || rest.String() != wantErr {
		t.Errorf("stdout:\n%s\nstderr:\n%s\nwant as without the error:"+
			"\n%s\n%s", tb.out, rest.String(), wantOut, wantErr)
	}
	r := runs(t, home)[0]
	if r.ID == ok.ID || r.Status != history.Passed || len(r.Results) != 1 ||
		r.FinishedAt.IsZero() {
		t.Errorf("run %s with %d results, finished %v; want it passed",
			r.Status, len(r.Results), r.FinishedAt)
	}
}

// TestRecord_NoReportBeforeAFile: a run with --report that stops before
// its first file copies no report: the one there is of an earlier run.
func TestRecord_NoReportBeforeAFile(t *testing.T) {
	ev := newEvents(t)
	// the querier fails: the reset before the first file fails
	srv := newSidecar(t, ev, http.StatusInternalServerError)
	root := t.TempDir()
	writeTests(t, root, map[string]string{
		"01.s/01.a.hurl": "", "01.s/suite.conf": "before = truncate:users\n"})
	writeProject(t, root, map[string]string{"report/index.html": "earlier"})
	tb := makeBed(t, root, ev, srv)
	home := bedHome(t, tb)
	tb.open(t, "")

	err := (&suiteCommand{clientOpts: clientOpts{URL: tb.url},
		Report: true}).run(context.Background(), tb.tg)

	if err == nil {
		t.Fatal("a failed reset: no error")
	}
	r := onlyRun(t, home)
	if r.Status != history.Aborted {
		t.Errorf("run %s, want aborted", r.Status)
	}
	if _, err := os.Stat(filepath.Join(home, "runs", r.ID)); err == nil {
		t.Error("a run that ran no file got the report of an earlier one")
	}
}

// TestRecord_Heartbeat: a run of the CLI beats its heartbeat while it
// goes.
func TestRecord_Heartbeat(t *testing.T) {
	defer func(d time.Duration) { heartbeatEvery = d }(heartbeatEvery)
	heartbeatEvery = 10 * time.Millisecond
	ev := newEvents(t)
	srv := newSidecar(t, ev, http.StatusOK)
	root := t.TempDir()
	writeTests(t, root, map[string]string{
		"01.s/01.a.hurl": "", "01.s/suite.conf": "before = none\n"})
	tb := manifestBed(t, root, ev, srv)
	home := bedHome(t, tb)
	tb.d.exec = func(string, []string, environ.Stdio) int {
		time.Sleep(100 * time.Millisecond)
		return 0
	}
	tb.open(t, "")

	if err := (&suiteCommand{}).run(context.Background(),
		tb.tg); err != nil {
		t.Fatal(err)
	}
	r := onlyRun(t, home)
	if !r.AliveAt.After(r.StartedAt) {
		t.Errorf("alive at %v, started at %v: no heartbeat", r.AliveAt,
			r.StartedAt)
	}
}

// TestRecord_HeartbeatAfterError: a write of the history that failed turns
// the recorder off but not its heartbeat: a run that goes on for longer
// than history.StaleAfter after the error is not marked interrupted, its
// stand freed, while it still runs.
func TestRecord_HeartbeatAfterError(t *testing.T) {
	defer func(d time.Duration) { heartbeatEvery = d }(heartbeatEvery)
	heartbeatEvery = 10 * time.Millisecond
	s := openHistory(t, t.TempDir())
	p, err := s.EnsureProject(t.Context(), "orders", t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	pid := os.Getpid()
	run, err := s.CreateRun(t.Context(), history.NewRun{ProjectID: p.ID,
		Dir: p.Dir, Trigger: history.TriggerCLI, PID: pid})
	if err != nil {
		t.Fatal(err)
	}
	r := &recorder{store: s, id: run.ID, ctx: context.Background()}
	r.fail(errors.New("disk I/O error")) // a write of a result failed
	r.beat(pid)
	defer r.stopBeat()

	deadline := time.Now().Add(5 * time.Second)
	for {
		got, err := s.Run(t.Context(), run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.AliveAt.After(run.AliveAt) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("alive at %v since it started at %v: the heartbeat "+
				"stopped at the error", got.AliveAt, run.AliveAt)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRecord_Attach: --run records into the run the agent claimed and
// keeps alive; a run that is not running is refused as it is, and one of
// another directory or stand, or a project that is not found, ends
// aborted.
func TestRecord_Attach(t *testing.T) {
	const agent = 777 // the pid of the agent
	notFound := errors.New("no .stend/stend.yaml here or above")
	tests := []struct {
		name   string
		dir    string // of the run; "" is the project's
		copy   string // the copy of the run
		finish bool   // the run has ended passed
		off    bool   // STEND_HISTORY=0
		id     string // --run; "" is the run
		find   error  // the error of finding the target
		git    bool   // the project is a git repository with a change
		err    string // %s is the run, %d the project's directory
		status history.Status
	}{
		{name: "attaches", status: history.Passed},
		{name: "revision", git: true, status: history.Passed},
		{name: "ended", finish: true,
			err: "--run %s: the run is passed, not running", status: history.Passed},
		{name: "unknown", id: "AAAAAAAAAAAAAAAA",
			err: "--run AAAAAAAAAAAAAAAA: no run AAAAAAAAAAAAAAAA", status: history.Running},
		{name: "history off", off: true,
			err:    "--run %s: STEND_HISTORY=0 turns the history off",
			status: history.Running},
		{name: "other directory", dir: "/elsewhere",
			err:    "--run %s: the run is of /elsewhere, not of %d",
			status: history.Aborted},
		{name: "other stand", copy: "b",
			err: "--run %s: the run is on the stand stend-orders-api_b, " +
				"not on the stand stend-orders-api",
			status: history.Aborted},
		{name: "no project", find: notFound, err: notFound.Error(),
			status: history.Aborted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer func(d time.Duration) { heartbeatEvery = d }(heartbeatEvery)
			heartbeatEvery = 10 * time.Millisecond
			ev := newEvents(t)
			srv := newSidecar(t, ev, http.StatusOK)
			root := t.TempDir()
			writeTests(t, root, map[string]string{
				"01.m/01.a.hurl":  "",
				"01.m/suite.conf": "before = none\n[matrix]\nlocale = en\n",
			})
			tb := manifestBed(t, root, ev, srv)
			tb.d.exec = func(string, []string, environ.Stdio) int {
				time.Sleep(50 * time.Millisecond)
				return 0
			}
			head := ""
			if tt.git {
				head = commitAll(t, root)
				writeTests(t, root, map[string]string{"01.m/01.a.hurl": "#"})
			}
			home := bedHome(t, tb)
			s := openHistory(t, home)
			p, err := s.EnsureProject(t.Context(), "orders-api", root, true)
			if err != nil {
				t.Fatal(err)
			}
			dir, stand := root, "stend-orders-api"
			if tt.dir != "" {
				dir = tt.dir
			}
			if tt.copy != "" {
				stand += "_" + tt.copy
			}
			queued, err := s.CreateRun(t.Context(), history.NewRun{
				ProjectID: p.ID, Dir: dir, Stand: stand, Name: tt.copy,
				Trigger: history.TriggerRerun})
			if err != nil {
				t.Fatal(err)
			}
			claimed, ok, err := s.Claim(t.Context(), agent)
			if err != nil || !ok || claimed.ID != queued.ID {
				t.Fatalf("claim: %+v, %v, %v", claimed, ok, err)
			}
			if tt.finish {
				if _, err := s.FinishRun(t.Context(), claimed.ID,
					history.Passed, ""); err != nil {
					t.Fatal(err)
				}
			}
			if tt.off {
				t.Setenv(manifest.HistoryVar, "0")
			}
			tb.open(t, "")
			id := cmp.Or(tt.id, claimed.ID)

			err = (&suiteCommand{Run: id}).attached(context.Background(),
				func() (*target, error) { return tb.tg, tt.find })

			want := strings.ReplaceAll(strings.ReplaceAll(tt.err, "%s",
				claimed.ID), "%d", root)
			if tt.err == "" && err != nil || tt.err != "" &&
				(err == nil || err.Error() != want) {
				t.Fatalf("err = %v, want %q", err, want)
			}
			r, err := s.Run(t.Context(), claimed.ID)
			if err != nil {
				t.Fatal(err)
			}
			if r.Status != tt.status {
				t.Errorf("run %s (%q), want %s", r.Status, r.Error,
					tt.status)
			}
			if tt.status == history.Aborted && r.Error != want {
				t.Errorf("run aborted with %q, want %q", r.Error, want)
			}
			if r.Revision != head || r.Dirty != tt.git {
				t.Errorf("run of the revision %q, dirty %t; want %q, %t",
					r.Revision, r.Dirty, head, tt.git)
			}
			if r.PID != agent || !r.AliveAt.Equal(claimed.AliveAt) {
				t.Errorf("run of pid %d alive at %v, want the agent's "+
					"%d at %v", r.PID, r.AliveAt, agent, claimed.AliveAt)
			}
			if tt.err != "" {
				if got := ev.list(t, root); len(got) != 0 {
					t.Errorf("events %q: want nothing run", got)
				}
				return
			}
			if got, want := results(r), []string{
				"1 tests/01.m/01.a.hurl m/a[locale=en] [locale=en] true",
			}; !slices.Equal(got, want) || r.Total != 1 {
				t.Errorf("results %q of %d, want %q", got, r.Total, want)
			}
			if p := srv.progress(); len(p) == 0 || p[0].Run != r.ID {
				t.Errorf("progress %+v: want the run %s", p, r.ID)
			}
		})
	}
}

// TestRecord_RunFlag: stend suite --run records into the run the agent
// claimed, and its help does not show the flag, which is the agent's.
func TestRecord_RunFlag(t *testing.T) {
	srv, path := fakeStend(t)
	root := filepath.Join(t.TempDir(), "orders-api")
	writeProject(t, root, map[string]string{
		".stend/stend.yaml":     minimal,
		"docker-compose.yml":    "services: {}\n",
		"tests/01.s/01.a.hurl":  "",
		"tests/01.s/suite.conf": "before = none\n",
	})
	home := t.TempDir()
	s := openHistory(t, home)
	p, err := s.EnsureProject(t.Context(), "orders-api", root, true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateRun(t.Context(), history.NewRun{ProjectID: p.ID,
		Dir: root, Stand: "stend-orders-api", Trigger: history.TriggerUI})
	if err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := s.Claim(t.Context(), os.Getpid())
	if err != nil || !ok {
		t.Fatalf("claim: %v, %v", ok, err)
	}
	env := []string{path, "STEND_TEST_ROOT=" + root, "STEND_HOME=" + home}

	r := runStend(t, root, env, "suite", "--run", claimed.ID, "--report")

	if r.code != 0 {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", r.code, r.stdout,
			r.stderr)
	}
	got, err := s.Run(t.Context(), claimed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != history.Passed || len(got.Results) != 1 ||
		got.PID != os.Getpid() {
		t.Errorf("run %s with %d results by %d, want passed with 1 by the "+
			"agent", got.Status, len(got.Results), got.PID)
	}
	if steps := srv.posted(); len(steps) == 0 || steps[0].Run != got.ID {
		t.Errorf("progress %+v: want the run %s", steps, got.ID)
	}
	if list := runs(t, home); len(list) != 1 {
		t.Errorf("%d runs, want the claimed one alone", len(list))
	}

	help := runStend(t, root, env, "suite", "--help")
	if help.code != 0 || !strings.Contains(help.stdout, "--report") ||
		strings.Contains(help.stdout, "--run") {
		t.Errorf("help of suite:\n%s\nwant no --run", help.stdout)
	}
}

// TestGitState: the revision of HEAD and whether a tracked file under the
// directory changed; untracked files and changes elsewhere in the
// repository do not count; outside git there is neither.
func TestGitState(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	repo := t.TempDir()
	writeProject(t, repo, map[string]string{"a/f": "1\n", "b/f": "1\n"})
	for _, args := range [][]string{{"init", "-q"}, {"add", "."},
		{"commit", "-q", "-m", "init"}} {
		git(t, repo, args...)
	}
	head := strings.TrimSpace(gitOut(t, repo, "rev-parse", "HEAD"))
	dir := filepath.Join(repo, "a")
	check := func(what, dir, wantRev string, wantDirty bool) {
		t.Helper()
		rev, dirty := gitState(t.Context(), dir)
		if rev != wantRev || dirty != wantDirty {
			t.Errorf("%s: %q, %v; want %q, %v", what, rev, dirty, wantRev,
				wantDirty)
		}
	}

	check("clean", dir, head, false)
	writeProject(t, dir, map[string]string{"new": "untracked\n"})
	writeProject(t, repo, map[string]string{"b/f": "2\n"})
	check("untracked here, changed elsewhere", dir, head, false)
	writeProject(t, dir, map[string]string{"f": "2\n"})
	check("changed", dir, head, true)
	check("outside git", t.TempDir(), "", false)
}

// commitAll makes dir a git repository with all its files committed, and
// returns the revision of its HEAD.
func commitAll(t *testing.T, dir string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."},
		{"commit", "-q", "-m", "init"}} {
		git(t, dir, args...)
	}
	return strings.TrimSpace(gitOut(t, dir, "rev-parse", "HEAD"))
}

// git runs git with args in dir, without the settings of this machine.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	gitOut(t, dir, args...)
}

// gitOut returns the output of git with args in dir, run without the
// settings of this machine.
func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=stend",
		"GIT_AUTHOR_EMAIL=stend@example.invalid", "GIT_COMMITTER_NAME=stend",
		"GIT_COMMITTER_EMAIL=stend@example.invalid")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return string(out)
}

// TestStartRecord_Stopped: a Ctrl-C before the history is open stops the
// recording without a warning: the run stops anyway.
func TestStartRecord_Stopped(t *testing.T) {
	ev := newEvents(t)
	srv := newSidecar(t, ev, http.StatusOK)
	root := t.TempDir()
	tb := manifestBed(t, root, ev, srv)
	home := bedHome(t, tb)
	tb.open(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	rec, err := startRecord(ctx, tb.tg)

	if rec != nil || err != nil {
		t.Errorf("startRecord: %v, %v; want nothing", rec, err)
	}
	if tb.err.Len() != 0 {
		t.Errorf("stderr:\n%s\nwant nothing", tb.err)
	}
	if list := runs(t, home); len(list) != 0 {
		t.Errorf("runs %+v, want none", list)
	}
}

// TestGitState_Timeout: a git that does not answer is given up after
// gitTimeout: the revision is unknown, and the run goes on.
func TestGitState_Timeout(t *testing.T) {
	defer func(d time.Duration) { gitTimeout = d }(gitTimeout)
	gitTimeout = 100 * time.Millisecond
	bin := fakeBin(t, map[string]string{"git": "#!/bin/sh\nexec sleep 30\n"})
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	began := time.Now()
	rev, dirty := gitState(t.Context(), t.TempDir())
	if took := time.Since(began); rev != "" || dirty ||
		took > 5*time.Second {
		t.Errorf("gitState: %q, %t after %s; want nothing after %s", rev,
			dirty, took, gitTimeout)
	}
}

// TestCopyTree: directories and regular files are copied, the entries at
// the top that skip names and symbolic links are not; a missing source
// copies nothing.
func TestCopyTree(t *testing.T) {
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "copy")
	writeProject(t, src, map[string]string{
		"index.html":           "i",
		"store/a.html":         "a",
		"coverage/index.html":  "c",
		"store/coverage/x":     "x",
		".copy-123/index.html": "old",
	})
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}

	if err := copyTree(src, dst, skipInReport); err != nil {
		t.Fatal(err)
	}

	var got []string
	err := filepath.WalkDir(dst, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dst, p)
			got = append(got, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"index.html", "store/a.html", "store/coverage/x"}
	if !slices.Equal(got, want) {
		t.Errorf("copied %q, want %q", got, want)
	}
	missing := filepath.Join(t.TempDir(), "none")
	if err := copyTree(missing, filepath.Join(t.TempDir(), "c"),
		nil); err != nil {
		t.Errorf("a missing source: %v", err)
	}
}
