package cli

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/assanoff/stend/internal/coverage"
	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/hurl"
)

// IDs of the stands of a parallel run of the default stand.
const (
	firstID  = "stend-orders-api"
	secondID = "stend-orders-api_default--2"
	thirdID  = "stend-orders-api_default--3"
)

// newParallelCase makes the project with the manifest yaml and files under
// tests/. Its stands are down; Provision brings any of them up.
func newParallelCase(t *testing.T, yaml string,
	files map[string]string) *testCase {
	t.Helper()
	ev := newEvents(t)
	srv := newSidecar(t, ev, http.StatusOK)
	root := t.TempDir()
	writeProject(t, root, map[string]string{".stend/stend.yaml": yaml})
	writeTests(t, root, files)
	tc := &testCase{root: root, ev: ev, id: firstID}
	tc.tb = manifestBed(t, root, ev, srv)
	d := tc.tb.d
	tc.d = d
	d.services = map[string][]environ.Service{}
	d.hook = func(method string, _ []string) {
		if method == "Provision" {
			id := d.envs[len(d.envs)-1].ID()
			d.services[id] = standServices(srv.addr())
		}
	}
	return tc
}

// noReset are suites named names, each of two files and without resets.
func noReset(names ...string) map[string]string {
	files := map[string]string{}
	for _, n := range names {
		files[n+"/01.a.hurl"] = ""
		files[n+"/02.b.hurl"] = ""
		files[n+"/suite.conf"] = "before = none\n"
	}
	return files
}

// isHurl tells whether cmd of Exec is a run of hurl.
func isHurl(cmd []string) bool {
	return len(cmd) > 3 && cmd[0] == "sh" && cmd[3] == "hurl"
}

// together makes the first n runs of hurl wait for each other: a copy runs
// one file at a time, so n copies have to run suites.
func together(d *fakeDriver, n int) {
	var mu sync.Mutex
	started := 0
	all := make(chan struct{})
	d.exec = func(_ string, cmd []string, s environ.Stdio) int {
		if !isHurl(cmd) {
			return 0
		}
		mu.Lock()
		if started++; started == n {
			close(all)
		}
		mu.Unlock()
		<-all
		_, _ = io.WriteString(s.Stderr, "Succ")
		_, _ = io.WriteString(s.Stderr, "ess\n")
		if badFile(cmd) {
			return 4
		}
		return 0
	}
}

// ran returns the files hurl ran on each stand, <suite>/<file> in order.
func (tc *testCase) ran() map[string][]string {
	out := map[string][]string{}
	for i, call := range tc.d.calls {
		f := strings.Fields(call)
		if f[0] != "Exec" || !strings.Contains(call, " --test ") {
			continue
		}
		id := tc.d.envs[i].ID()
		for _, a := range f {
			if strings.HasSuffix(a, ".hurl") {
				out[id] = append(out[id], strings.TrimPrefix(a, "tests/"))
			}
		}
	}
	return out
}

// started returns the suites of the files hurl ran, in the order they
// started on all stands.
func (tc *testCase) started() []string {
	var out []string
	for _, call := range tc.d.calls {
		if !strings.HasPrefix(call, "Exec ") ||
			!strings.Contains(call, " --test ") {
			continue
		}
		for a := range strings.FieldsSeq(call) {
			if strings.HasSuffix(a, ".hurl") {
				out = append(out, path.Dir(strings.TrimPrefix(a, "tests/")))
			}
		}
	}
	return out
}

// parallelTest is stend test --parallel n.
func parallelTest(n int) *testCommand {
	return &testCommand{Parallel: &n}
}

// TestParallel: every suite runs once, whole and in order, on one of the
// copies, which all run some; the sources are built once, and the run is one
// run of the history with the totals of all copies.
func TestParallel(t *testing.T) {
	names := []string{"01.s", "02.s", "03.s", "04.s", "05.s", "06.s"}
	files := noReset(names...)
	files["05.s/03.bad.hurl"] = ""
	tc := newParallelCase(t, standManifest+"source: .\ncoverage: {}\n",
		files)
	together(tc.d, 3)
	out, errOut, err := tc.run(t, parallelTest(3))
	var failed filesFailedError
	if !errors.As(err, &failed) || failed != 1 {
		t.Fatalf("err = %v, want 1 file failed", err)
	}

	seen := map[string]int{}
	ran := tc.ran()
	for id, got := range ran {
		var want []string // the suites of the copy, whole
		for _, f := range got {
			if s := path.Dir(f); path.Base(f) == "01.a.hurl" {
				seen[s]++
				want = append(want, s+"/01.a.hurl", s+"/02.b.hurl")
				if s == "05.s" {
					want = append(want, s+"/03.bad.hurl")
				}
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s ran %q, want %q", id, got, want)
		}
	}
	if len(ran) != 3 {
		t.Errorf("stands %v ran suites, want 3", ran)
	}
	for _, n := range names {
		if seen[n] != 1 {
			t.Errorf("%s ran %d times, want 1", n, seen[n])
		}
	}

	builds := tc.calls("build")
	if !slices.Equal(builds, []string{"build " + firstID}) {
		t.Errorf("builds %q, want one, of the first stand", builds)
	}
	ups := tc.calls("Provision")
	if len(ups) != 3 || ups[0] != "Provision "+firstID {
		t.Errorf("ups %q, want the first stand, then two copies", ups)
	}
	if strings.Count(out, "SUITE:") != 1 ||
		!strings.HasPrefix(out, "SUITE: passed=12 failed=1 (files=13)\n") {
		t.Errorf("stdout:\n%s", out)
	}
	if !strings.HasSuffix(out, "\nRemove all of them with: stend down\n") {
		t.Errorf("stdout does not end with the command for all:\n%s", out)
	}
	for _, down := range []string{"stend down\n",
		"stend down --name default--2\n", "stend down --name default--3\n"} {
		if !strings.Contains(out, "Remove it with: "+down) {
			t.Errorf("stdout has no %q:\n%s", down, out)
		}
	}
	for _, line := range []string{"[default] [INFO] Running ",
		"[default--2] [INFO] Running ", "[default--3] [INFO] Running ",
		"\n[default--2] Success\n"} {
		if !strings.Contains(errOut, line) {
			t.Errorf("stderr has no %q:\n%s", line, errOut)
		}
	}

	run := onlyRun(t, tc.tb.s.Home)
	if run.Status != history.Failed || run.Stand != firstID ||
		run.Total != 13 || run.Passed != 12 || run.Failed != 1 {
		t.Errorf("run %+v", run)
	}
}

// fileTime is the time of a file, <suite>/<file>, in one matrix variant of
// an earlier run.
type fileTime struct {
	file, variant string
	ms            int
}

// earlier records a run of the project of tc that ended with status.
func (tc *testCase) earlier(t *testing.T, status history.Status,
	times ...fileTime) {
	t.Helper()
	ctx := t.Context()
	s := openHistory(t, tc.tb.s.Home)
	p, err := s.EnsureProject(ctx, "orders-api", tc.root, true)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.CreateRun(ctx, history.NewRun{ProjectID: p.ID, Dir: tc.root,
		Stand: firstID, PID: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range times {
		if _, err := s.AddResult(ctx, r.ID, history.Result{
			File: "tests/" + f.file, Variant: f.variant, OK: true,
			TimeMS: f.ms}); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := s.FinishRun(ctx, r.ID, status, ""); err != nil || !ok {
		t.Fatalf("FinishRun: %t, %v", ok, err)
	}
}

// breakResults makes the durations of the history of tc unreadable: those of
// a file with two variants add up to more than an integer holds. It still
// takes runs and results.
func (tc *testCase) breakResults(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(tc.tb.s.Home, "stend.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(),
		"UPDATE results SET time_ms = 9223372036854775807"); err != nil {
		t.Fatal(err)
	}
}

// inTurn makes the first run of hurl wait until n have started. With suites
// of one file and two copies, one copy then runs all suites but one, so they
// start in the order of the queue, the first two aside.
func inTurn(d *fakeDriver, n int) {
	var mu sync.Mutex
	started := 0
	all := make(chan struct{})
	d.exec = func(_ string, cmd []string, _ environ.Stdio) int {
		if !isHurl(cmd) {
			return 0
		}
		mu.Lock()
		started++
		first := started == 1
		if started == n {
			close(all)
		}
		mu.Unlock()
		if first {
			<-all
		}
		return 0
	}
}

// TestParallel_Order: the suites are handed out by the durations of their
// files in the last complete run of each, longest first, after those without
// one, also when the last run was of a part of the suites (--only); without
// durations, and on one copy, in discovery order.
func TestParallel_Order(t *testing.T) {
	discovery := []string{"01.s", "02.s", "03.s", "04.s", "05.s"}
	// 04.s is the longest by its variants; 02.s and 05.s are equal
	times := []fileTime{{"01.s/a.hurl", "", 10}, {"02.s/a.hurl", "", 30},
		{"03.s/a.hurl", "", 40}, {"04.s/a.hurl", "x=1", 35},
		{"04.s/a.hurl", "x=2", 35}, {"05.s/a.hurl", "", 30}}
	const (
		info = "[INFO] Longest suites first, by the last durations of their " +
			"files\n"
		warn = "[WARN] history: read the durations of the suites: "
	)
	tests := []struct {
		name   string
		copies int
		setup  func(t *testing.T, tc *testCase)
		timed  bool // by durations
		want   []string
		warn   bool
	}{
		{name: "history", copies: 2,
			setup: func(t *testing.T, tc *testCase) {
				tc.earlier(t, history.Failed, times...)
				tc.earlier(t, history.Aborted, fileTime{"01.s/a.hurl", "", 99})
			},
			timed: true,
			want:  []string{"04.s", "03.s", "02.s", "05.s", "01.s"}},
		{name: "unknown suites", copies: 2,
			setup: func(t *testing.T, tc *testCase) {
				tc.earlier(t, history.Passed, times[0], times[2],
					times[5], fileTime{"04.s/gone.hurl", "", 99})
			},
			timed: true,
			want:  []string{"02.s", "04.s", "03.s", "05.s", "01.s"}},
		{name: "after a part", copies: 2,
			setup: func(t *testing.T, tc *testCase) {
				tc.earlier(t, history.Passed, times...)
				tc.earlier(t, history.Passed, fileTime{"01.s/a.hurl", "", 35})
			},
			timed: true,
			want:  []string{"04.s", "03.s", "01.s", "02.s", "05.s"}},
		{name: "no history", copies: 2, want: discovery},
		{name: "no complete run", copies: 2,
			setup: func(t *testing.T, tc *testCase) {
				tc.earlier(t, history.Aborted, times...)
			},
			want: discovery},
		{name: "no suite known", copies: 2,
			setup: func(t *testing.T, tc *testCase) {
				tc.earlier(t, history.Passed, fileTime{"old/a.hurl", "", 9})
			},
			want: discovery},
		{name: "unreadable results", copies: 2, warn: true,
			setup: func(t *testing.T, tc *testCase) {
				tc.earlier(t, history.Passed, times...)
				tc.breakResults(t)
			},
			want: discovery},
		{name: "one copy does not read", copies: 1,
			setup: func(t *testing.T, tc *testCase) {
				tc.earlier(t, history.Passed, times...)
				tc.breakResults(t)
			},
			want: discovery},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{}
			for _, s := range discovery {
				files[s+"/a.hurl"] = ""
				files[s+"/suite.conf"] = "before = none\n"
			}
			tc := newParallelCase(t, standManifest, files)
			if tt.setup != nil {
				tt.setup(t, tc)
			}
			if tt.copies > 1 {
				inTurn(tc.d, len(discovery))
			}
			_, errOut, err := tc.run(t, parallelTest(tt.copies))
			if err != nil {
				t.Fatal(err)
			}
			got := tc.started()
			want := slices.Clone(tt.want)
			if tt.copies > 1 { // the first two start at the same time
				slices.Sort(got[:min(2, len(got))])
				slices.Sort(want[:2])
			}
			if !slices.Equal(got, want) {
				t.Errorf("order %q, want %q", got, want)
			}
			if got := strings.Contains(errOut, info); got != tt.timed {
				t.Errorf("by durations %t, want %t:\n%s", got, tt.timed,
					errOut)
			}
			if got := strings.Contains(errOut, warn); got != tt.warn ||
				strings.Count(errOut, "[WARN] history") > 1 {
				t.Errorf("warned %v, want %v:\n%s", got, tt.warn, errOut)
			}
		})
	}
}

// TestParallel_NoHistory: a history that cannot be opened is one warning,
// and the suites run in discovery order.
func TestParallel_NoHistory(t *testing.T) {
	tc := newParallelCase(t, standManifest, noReset("01.s", "02.s"))
	db := filepath.Join(tc.tb.s.Home, "stend.db")
	if err := os.MkdirAll(db, 0o755); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := tc.run(t, parallelTest(2))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(errOut, "[WARN] history: ") != 1 ||
		strings.Contains(errOut, "Longest suites first") {
		t.Errorf("stderr:\n%s", errOut)
	}
	if n := len(tc.started()); n != 4 {
		t.Errorf("%d files ran, want 4", n)
	}
}

// TestParallel_One: with one copy, or one suite, stend test does and prints
// what it does without --parallel.
func TestParallel_One(t *testing.T) {
	tests := []struct {
		name   string
		yaml   string
		suites []string
		cmd    *testCommand
	}{
		{name: "flag", suites: []string{"01.s", "02.s"},
			cmd: parallelTest(1)},
		{name: "flag over the manifest", yaml: "parallel: 3\n",
			suites: []string{"01.s", "02.s"}, cmd: parallelTest(1)},
		{name: "one suite", suites: []string{"01.s"}, cmd: parallelTest(4)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var outs, errOuts, calls []string
			for i, c := range []*testCommand{{}, tt.cmd} {
				yaml := standManifest
				if i == 1 {
					yaml += tt.yaml
				}
				tc := newParallelCase(t, yaml, noReset(tt.suites...))
				out, errOut, err := tc.run(t, c)
				if err != nil {
					t.Fatal(err)
				}
				addr, _ := tc.d.services[firstID][1].Addr(8081)
				clean := strings.NewReplacer(tc.root, "ROOT", addr, "ADDR")
				outs = append(outs, clean.Replace(out))
				errOuts = append(errOuts, clean.Replace(errOut))
				calls = append(calls, fmt.Sprint(len(tc.d.calls),
					tc.calls("Provision"), tc.ran()))
			}
			for what, got := range map[string][]string{"stdout": outs,
				"stderr": errOuts, "calls": calls} {
				if got[0] != got[1] {
					t.Errorf("%s:\n%s\nwant:\n%s", what, got[1], got[0])
				}
			}
		})
	}
}

// TestParallel_Copies: the manifest gives the number of copies, the suites
// bound it, and the copies of a named stand are named after it.
func TestParallel_Copies(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		cmd  *testCommand
		want []string // stands, sorted
	}{
		{name: "manifest", yaml: "parallel: 2\n", cmd: &testCommand{},
			want: []string{firstID, secondID}},
		{name: "flag over the manifest", yaml: "parallel: 2\n",
			cmd: parallelTest(3), want: []string{firstID, secondID, thirdID}},
		{name: "fewer suites", cmd: parallelTest(8),
			want: []string{firstID, secondID, thirdID}},
		{name: "named", cmd: &testCommand{Parallel: new(2), Name: "b"},
			want: []string{firstID + "_b", firstID + "_b--2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tc := newParallelCase(t, standManifest+tt.yaml,
				noReset("01.s", "02.s", "03.s"))
			if _, _, err := tc.run(t, tt.cmd); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, c := range tc.calls("Provision") {
				got = append(got, strings.TrimPrefix(c, "Provision "))
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Errorf("stands %q, want %q", got, tt.want)
			}
		})
	}
}

// TestParallel_NoBuild: a copy that runs is left as it is; the first that
// does not is built, with the coverage of the first stand and without its
// fixed ports, and the next is not built again.
func TestParallel_NoBuild(t *testing.T) {
	tc := newParallelCase(t, standManifest+"coverage: {}\n",
		noReset("01.s", "02.s", "03.s"))
	env, err := tc.tb.s.find("")
	if err != nil {
		t.Fatal(err)
	}
	env.FixedPorts, env.Cover = true, false
	if err := env.SaveStarted(); err != nil {
		t.Fatal(err)
	}
	if err := tc.d.Provision(t.Context(), env); err != nil {
		t.Fatal(err)
	}
	c := parallelTest(3)
	c.NoBuild = true
	if _, _, err := tc.run(t, c); err != nil {
		t.Fatal(err)
	}
	if got := tc.calls("build"); !slices.Equal(got,
		[]string{"build " + secondID}) {
		t.Errorf("builds %q, want one, of the second stand", got)
	}
	want := []string{"Provision " + firstID, "Provision " + secondID,
		"Provision " + thirdID}
	if got := tc.calls("Provision"); !slices.Equal(got, want) {
		t.Errorf("ups %q, want %q", got, want)
	}
	for i, call := range tc.d.calls {
		e := tc.d.envs[i]
		if strings.HasPrefix(call, "Provision ") && e.Name != "" &&
			(e.FixedPorts || e.Cover) {
			t.Errorf("%s: FixedPorts %v, Cover %v, want neither", e.ID(),
				e.FixedPorts, e.Cover)
		}
	}
}

// TestParallel_Source: --source gives every copy the sources, which are
// built once, when nothing else on this machine names them.
func TestParallel_Source(t *testing.T) {
	tc := newParallelCase(t, standManifest+gitSource,
		noReset("01.s", "02.s", "03.s"))
	src := t.TempDir()
	c := parallelTest(3)
	c.Source = src
	if _, _, err := tc.run(t, c); err != nil {
		t.Fatal(err)
	}
	if got := tc.calls("build"); !slices.Equal(got,
		[]string{"build " + firstID}) {
		t.Errorf("builds %q, want one, of the first stand", got)
	}
	if got := tc.calls("Provision"); len(got) != 3 {
		t.Errorf("ups %q, want three", got)
	}
	// compose may need the sources for any command
	for i, call := range tc.d.calls {
		if got := tc.d.envs[i].Source; got != src {
			t.Errorf("%s: Source %q, want %q", call, got, src)
		}
	}
}

func TestIsCopyOf(t *testing.T) {
	tests := []struct {
		name, base string
		want       bool
	}{
		{"default--2", "", true},
		{"default--12", "", true},
		{"b--2", "b", true},
		{"b--2--3", "b--2", true},
		{"", "", false},
		{"b", "b", false},
		{"b--2", "", false},
		{"default--2", "b", false},
		{"ab--2", "b", false},
		{"b--2--3", "b", false},
		{"b--1", "b", false},
		{"b--02", "b", false},
		{"b--x", "b", false},
		{"b--", "b", false},
	}
	for _, tt := range tests {
		if got := isCopyOf(tt.name, tt.base); got != tt.want {
			t.Errorf("isCopyOf(%q, %q) = %v, want %v", tt.name, tt.base, got,
				tt.want)
		}
	}
}

// TestParallel_ResetFails: a reset that fails on one copy stops the hurl
// that runs on the other, and no suite starts after it.
func TestParallel_ResetFails(t *testing.T) {
	files := noReset("01.s", "02.s", "03.s", "04.s")
	files["02.s/suite.conf"] = "before = remigrate\n"
	tc := newParallelCase(t, standManifest, files)
	var once sync.Once
	stopped := make(chan struct{})
	tc.d.exec = func(_ string, cmd []string, _ environ.Stdio) int {
		switch {
		case isHurl(cmd):
			<-stopped // the first suite goes on until it is stopped
		case slices.Contains(cmd, "orders-api migrate reset"):
			return 1
		case strings.Contains(strings.Join(cmd, " "), "kill -KILL"):
			once.Do(func() { close(stopped) })
		}
		return 0
	}
	out, _, err := tc.run(t, parallelTest(2))
	if err == nil || !strings.Contains(err.Error(),
		`reset before="remigrate" (02.s)`) {
		t.Fatalf("err = %v, want the failed reset", err)
	}
	var ran []string
	for _, files := range tc.ran() {
		ran = append(ran, files...)
	}
	if !slices.Equal(ran, []string{"01.s/01.a.hurl"}) {
		t.Errorf("ran %q, want the first file only", ran)
	}
	if strings.Contains(out, "SUITE:") ||
		strings.Count(out, "Remove it with:") != 2 {
		t.Errorf("stdout:\n%s", out)
	}
	if run := onlyRun(t, tc.tb.s.Home); run.Status != history.Aborted {
		t.Errorf("run %+v, want it aborted", run)
	}
}

// fakeReports are the reports in the sidecars of a run: every run of hurl
// leaves one of its file, and tar writes those of a sidecar out.
type fakeReports struct {
	mu    sync.Mutex
	files map[string]string // of a report directory in a sidecar
}

// run is a run of hurl with the arguments cmd; it returns the exit code.
func (r *fakeReports) run(cmd []string) int {
	dir := cmd[slices.Index(cmd, "--report-json")+1]
	i := slices.IndexFunc(cmd, func(a string) bool {
		return strings.HasSuffix(a, ".hurl")
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.files == nil {
		r.files = map[string]string{}
	}
	r.files[dir] = cmd[i]
	if badFile(cmd) {
		return 4
	}
	return 0
}

// tar writes the reports that cmd, tar -c -f - -C <dir> ., asks for to w.
func (r *fakeReports) tar(cmd []string, w io.Writer) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	files := map[string]string{}
	for dir, f := range r.files {
		run, ok := strings.CutPrefix(dir, cmd[5]+"/")
		if !ok {
			continue
		}
		files[run+"/store/"+strings.ReplaceAll(f, "/", "_")+".html"] = f
		files[run+"/report.json"] = fmt.Sprintf(
			`[{"filename":%q,"success":%t}]`, f, !badFile([]string{f}))
		files[run+"/index.html"] = "<table><tbody>\n<tr><td>" + f +
			"</td></tr>\n</tbody></table>"
	}
	tw := tar.NewWriter(w)
	for name, body := range files {
		_ = tw.WriteHeader(&tar.Header{Name: "./" + name, Mode: 0o644,
			Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = io.WriteString(tw, body)
	}
	_ = tw.Close()
	return 0
}

// newReportCase is newParallelCase of a project with coverage, whose
// applications on the first n stands have written their meta-data, and with
// an earlier report. built gets the options of the coverage reports.
func newReportCase(t *testing.T, n int, files map[string]string) (tc *testCase,
	built *[]coverage.Options) {
	t.Helper()
	tc = newParallelCase(t, standManifest+"source: .\ncoverage: {}\n", files)
	old := map[string]string{
		".stend/state/report/report.json":    "old",
		".stend/state/report/store/old.html": "old",
	}
	for i := range n {
		name := environ.DefaultName
		if i > 0 {
			name = copyName("", i+1)
		}
		old[".stend/state/envs/"+name+"/covdata/covmeta.1"] = ""
	}
	writeProject(t, tc.root, old)
	built = new([]coverage.Options)
	tc.tb.s.buildCoverage = func(o coverage.Options) (coverage.Summary,
		error) {
		*built = append(*built, o)
		writeProject(t, o.OutDir, map[string]string{"coverage.out": "new"})
		return coverage.Summary{Statements: 2, Covered: 1, Files: 1,
			IndexPath: filepath.Join(o.OutDir, "index.html")}, nil
	}
	return tc, built
}

// reported returns the files of the report in dir, <suite>/<file> in its
// order, and checks that its page and its store have the same ones.
func reported(t *testing.T, dir string) []string {
	t.Helper()
	rep, err := hurl.ParseReport(dir)
	if err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	var files, rows []string
	for _, f := range rep {
		files = append(files, strings.TrimPrefix(f.Filename, "tests/"))
		rows = append(rows, "<tr><td>"+f.Filename+"</td></tr>")
		stored := strings.ReplaceAll(f.Filename, "/", "_") + ".html"
		if !hurl.FileExists(filepath.Join(dir, "store", stored)) {
			t.Errorf("%s: no %s in store", dir, stored)
		}
	}
	if !strings.Contains(string(page), strings.Join(rows, "\n")) ||
		strings.Count(string(page), "<tr>") != len(rows) {
		t.Errorf("%s: index.html:\n%s\nwant the rows:\n%s", dir, page,
			strings.Join(rows, "\n"))
	}
	return files
}

// TestParallel_Report: --report leaves one report of all copies where a run
// on one stand leaves it, its files in the order of the suites, and one
// coverage report of the counters of all applications, each of which
// restarts to write them; the run of the history has copies of both.
func TestParallel_Report(t *testing.T) {
	names := []string{"01.s", "02.s", "03.s", "04.s"}
	files := noReset(names...)
	files["03.s/03.bad.hurl"] = ""
	tc, built := newReportCase(t, 3, files)
	// the last suites first
	tc.earlier(t, history.Passed, fileTime{"01.s/01.a.hurl", "", 1},
		fileTime{"02.s/01.a.hurl", "", 2}, fileTime{"03.s/01.a.hurl", "", 3},
		fileTime{"04.s/01.a.hurl", "", 4})
	var reports fakeReports
	together(tc.d, 3)
	wait := tc.d.exec
	tc.d.exec = func(service string, cmd []string, s environ.Stdio) int {
		if cmd[0] == "tar" {
			return reports.tar(cmd, s.Stdout)
		}
		wait(service, cmd, s)
		if isHurl(cmd) {
			return reports.run(cmd)
		}
		return 0
	}
	c := parallelTest(3)
	c.Report = true
	out, errOut, err := tc.run(t, c)
	var failed filesFailedError
	if !errors.As(err, &failed) || failed != 1 {
		t.Fatalf("err = %v, want 1 file failed\n%s", err, errOut)
	}

	report := filepath.Join(tc.root, ".stend", "state", "report")
	want := []string{"01.s/01.a.hurl", "01.s/02.b.hurl", "02.s/01.a.hurl",
		"02.s/02.b.hurl", "03.s/01.a.hurl", "03.s/02.b.hurl",
		"03.s/03.bad.hurl", "04.s/01.a.hurl", "04.s/02.b.hurl"}
	if got := reported(t, report); !slices.Equal(got, want) {
		t.Errorf("report of %q, want %q", got, want)
	}
	if hurl.FileExists(filepath.Join(report, "store", "old.html")) {
		t.Error("the store of the earlier report is still there")
	}
	head := "[REPORT] HTML report: file://" + report + "/index.html\n" +
		"SUITE: passed=8 failed=1 (files=9)\n" +
		"COVERAGE: 50.0% of statements (1/2) in 1 files\n" +
		"[REPORT] file://" + report + "/coverage/index.html\n" +
		firstID + " stays up\n"
	if !strings.HasPrefix(out, head) {
		t.Errorf("stdout:\n%s\nwant first:\n%s", out, head)
	}

	envs := filepath.Join(tc.root, ".stend", "state", "envs")
	cover := coverage.Options{SrcDir: tc.root, Title: "orders-api",
		OutDir: filepath.Join(report, "coverage")}
	for i, id := range []string{firstID, secondID, thirdID} {
		name := []string{"default", "default--2", "default--3"}[i]
		cover.DataDirs = append(cover.DataDirs,
			filepath.Join(envs, name, "covdata"))
		for _, method := range []string{"Stop", "Start"} {
			if call := method + " " + id + " app"; !slices.Contains(
				tc.calls(method), call) {
				t.Errorf("no %q", call)
			}
		}
	}
	if !reflect.DeepEqual(*built, []coverage.Options{cover}) {
		t.Errorf("coverage reports %+v, want one, %+v", *built, cover)
	}
	left, err := filepath.Glob(filepath.Join(envs, "*", "parts-*"))
	if err != nil || len(left) > 0 {
		t.Errorf("reports of the copies are left: %q, %v", left, err)
	}

	last := runs(t, tc.tb.s.Home)[0]
	dir := filepath.Join(tc.tb.s.Home, "runs", last.ID)
	if got := reported(t, filepath.Join(dir, "report")); !slices.Equal(got,
		want) {
		t.Errorf("the history has a report of %q, want %q", got, want)
	}
	if !hurl.FileExists(filepath.Join(dir, "coverage", "coverage.out")) {
		t.Error("the history has no coverage report")
	}
}

// TestParallel_Report_Aborted: after an error that stops the copies the
// report has the files that ran, and the coverage report is built; no
// totals are printed.
func TestParallel_Report_Aborted(t *testing.T) {
	files := noReset("01.s", "02.s")
	files["02.s/suite.conf"] = "before = remigrate\n"
	tc, built := newReportCase(t, 2, files)
	var reports fakeReports
	copied, stopped := make(chan struct{}), make(chan struct{})
	tc.d.exec = func(_ string, cmd []string, s environ.Stdio) int {
		line := strings.Join(cmd, " ")
		switch {
		case strings.Contains(line, "01.s/02.b.hurl"):
			close(copied) // the report of the first file is there
			<-stopped
		case isHurl(cmd):
			return reports.run(cmd)
		case cmd[0] == "tar":
			return reports.tar(cmd, s.Stdout)
		case strings.Contains(line, "orders-api migrate reset"):
			<-copied
			return 1
		case strings.Contains(line, "kill -KILL"):
			close(stopped)
		}
		return 0
	}
	c := parallelTest(2)
	c.Report = true
	out, errOut, err := tc.run(t, c)
	if err == nil || !strings.Contains(err.Error(), "(02.s)") {
		t.Fatalf("err = %v, want the failed reset\n%s", err, errOut)
	}
	want := []string{"01.s/01.a.hurl"}
	report := filepath.Join(tc.root, ".stend", "state", "report")
	if got := reported(t, report); !slices.Equal(got, want) {
		t.Errorf("report of %q, want %q", got, want)
	}
	if len(*built) != 1 || strings.Contains(out, "SUITE:") {
		t.Errorf("coverage reports %+v, stdout:\n%s", *built, out)
	}
	run := onlyRun(t, tc.tb.s.Home)
	if got := reported(t, filepath.Join(tc.tb.s.Home, "runs", run.ID,
		"report")); run.Status != history.Aborted || !slices.Equal(got,
		want) {
		t.Errorf("run %+v with a report of %q, want it aborted, of %q", run,
			got, want)
	}
}

// TestParallel_Report_NotCopied: the reports of copies that cannot be copied
// stop no copy: every file runs, the totals are printed and the run is
// recorded by its files, with the reports that were copied; the error names
// the stand.
func TestParallel_Report_NotCopied(t *testing.T) {
	const noCopy = ": copy the report out of the sidecar: tar: exit status 1"
	tests := []struct {
		name string
		none bool // no report is copied, else only that of one stand is not
	}{
		{name: "one"},
		{name: "none", none: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tc, _ := newReportCase(t, 2, noReset("01.s", "02.s", "03.s"))
			var (
				reports fakeReports
				mu      sync.Mutex
				broken  string // the directory of the reports not copied
			)
			together(tc.d, 2)
			wait := tc.d.exec
			tc.d.exec = func(service string, cmd []string,
				s environ.Stdio) int {
				if cmd[0] == "tar" {
					mu.Lock()
					broken = cmp.Or(broken, cmd[5])
					fail := tt.none || broken == cmd[5]
					mu.Unlock()
					if fail {
						return 1
					}
					return reports.tar(cmd, s.Stdout)
				}
				wait(service, cmd, s)
				if isHurl(cmd) {
					return reports.run(cmd)
				}
				return 0
			}
			c := parallelTest(2)
			c.Report = true
			out, errOut, err := tc.run(t, c)
			if err == nil || !strings.HasPrefix(err.Error(), firstID) ||
				!strings.Contains(err.Error(), noCopy) {
				t.Fatalf("err = %v, want the stand and %q\n%s", err, noCopy,
					errOut)
			}
			if !strings.Contains(out, "SUITE: passed=6 failed=0 (files=6)\n") ||
				strings.Contains(out, "[REPORT] HTML report:") == tt.none {
				t.Errorf("stdout:\n%s", out)
			}
			run := onlyRun(t, tc.tb.s.Home)
			if run.Status != history.Passed || run.Passed != 6 ||
				run.Error != err.Error() {
				t.Errorf("run %+v, want it passed with the error %q", run, err)
			}
			kept := filepath.Join(tc.tb.s.Home, "runs", run.ID, "report")
			if tt.none {
				if hurl.FileExists(filepath.Join(kept, "report.json")) {
					t.Error("the history has a report, want none")
				}
				return
			}
			got := reported(t, filepath.Join(tc.root, ".stend", "state",
				"report"))
			if len(got) == 0 || len(got) >= 6 ||
				!slices.Equal(reported(t, kept), got) {
				t.Errorf("report of %q, want the files of one stand, also in "+
					"the history", got)
			}
		})
	}
}

// TestReport_None: a run none of whose files left a report has none, and not
// that of an earlier run: it prints no link and records no report.
func TestReport_None(t *testing.T) {
	for _, copies := range []int{1, 2} {
		t.Run(fmt.Sprintf("%d stands", copies), func(t *testing.T) {
			tc, _ := newReportCase(t, 0, noReset("01.s", "02.s"))
			var reports fakeReports // empty: hurl wrote none
			tc.d.exec = func(_ string, cmd []string, s environ.Stdio) int {
				if cmd[0] == "tar" {
					return reports.tar(cmd, s.Stdout)
				}
				return 0
			}
			c := parallelTest(copies)
			c.Report = true
			out, errOut, _ := tc.run(t, c)
			if !strings.Contains(out, "SUITE: passed=4 failed=0 (files=4)\n") ||
				strings.Contains(out, "[REPORT]") {
				t.Errorf("stdout:\n%s\nwant no report\nstderr:\n%s", out, errOut)
			}
			if hurl.HasReport(filepath.Join(tc.root, ".stend", "state", "report")) {
				t.Error("the report of an earlier run stays")
			}
			run := onlyRun(t, tc.tb.s.Home)
			if hurl.HasReport(filepath.Join(tc.tb.s.Home, "runs", run.ID, "report")) {
				t.Error("the history has the report of an earlier run")
			}
		})
	}
}

// TestParallel_Report_NotMerged: a run whose files passed fails, as on one
// stand, when the reports of its copies cannot be put together: a CI job
// would else be green without a report, or with that of an earlier run.
func TestParallel_Report_NotMerged(t *testing.T) {
	tc, _ := newReportCase(t, 0, noReset("01.s", "02.s"))
	report := filepath.Join(tc.root, ".stend", "state", "report")
	if err := os.RemoveAll(report); err != nil {
		t.Fatal(err)
	}
	writeProject(t, tc.root, map[string]string{
		".stend/state/report": "a file where the report goes"})
	var reports fakeReports
	tc.d.exec = func(_ string, cmd []string, s environ.Stdio) int {
		switch {
		case isHurl(cmd):
			return reports.run(cmd)
		case cmd[0] == "tar":
			return reports.tar(cmd, s.Stdout)
		}
		return 0
	}
	c := parallelTest(2)
	c.Report = true
	out, errOut, err := tc.run(t, c)
	const want = "merge the reports of the copies: "
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("err = %v, want %q\n%s", err, want, errOut)
	}
	if !strings.Contains(out, "SUITE: passed=4 failed=0 (files=4)\n") ||
		strings.Contains(out, "[REPORT]") {
		t.Errorf("stdout:\n%s\nwant the totals and no report", out)
	}
	run := onlyRun(t, tc.tb.s.Home)
	if run.Status != history.Passed || run.Error != err.Error() {
		t.Errorf("run %+v, want it passed with the error %q", run, err)
	}
}

// TestParallel_Report_Warnings: a copy that does not come up leaves the
// earlier report; an application that does not write its counters costs the
// coverage report, and one that runs without coverage is named.
func TestParallel_Report_Warnings(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name   string
		covers int // stands with counters
		errs   map[string]error
		err    string
		warn   string
		built  int
		report bool // of this run
	}{
		{name: "not up", covers: 2, err: "start " + secondID + ": boom",
			errs: map[string]error{"Provision " + secondID: boom}},
		{name: "no counters", covers: 2, report: true,
			errs: map[string]error{"Stop " + secondID: boom},
			warn: "[WARN] coverage: boom\n"},
		{name: "without coverage", covers: 1, report: true, built: 1,
			warn: "[WARN] coverage: " + secondID + " runs without coverage"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tc, built := newReportCase(t, tt.covers, noReset("01.s", "02.s"))
			tc.d.errs = tt.errs
			var reports fakeReports
			tc.d.exec = func(_ string, cmd []string, s environ.Stdio) int {
				switch {
				case isHurl(cmd):
					return reports.run(cmd)
				case cmd[0] == "tar":
					return reports.tar(cmd, s.Stdout)
				}
				return 0
			}
			c := parallelTest(2)
			c.Report = true
			_, errOut, err := tc.run(t, c)
			if got := fmt.Sprint(err); tt.err != "" && got != tt.err ||
				tt.err == "" && err != nil {
				t.Fatalf("err = %v, want %q", err, tt.err)
			}
			if !strings.Contains(errOut, tt.warn) ||
				tt.warn == "" && strings.Contains(errOut, "[WARN]") {
				t.Errorf("stderr:\n%s\nwant %q", errOut, tt.warn)
			}
			if len(*built) != tt.built {
				t.Errorf("%d coverage reports, want %d", len(*built),
					tt.built)
			}
			report := filepath.Join(tc.root, ".stend", "state", "report")
			if !tt.report {
				data, err := os.ReadFile(filepath.Join(report, "report.json"))
				if err != nil || string(data) != "old" {
					t.Errorf("report.json = %q, %v; want the old one", data,
						err)
				}
				return
			}
			if got := reported(t, report); len(got) != 4 {
				t.Errorf("report of %q, want 4 files", got)
			}
		})
	}
}

// TestParallel_Stopped: the end of the context, a Ctrl-C, ends the run
// aborted, and the copies are still shown.
func TestParallel_Stopped(t *testing.T) {
	tc := newParallelCase(t, standManifest, noReset("01.s", "02.s"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tc.d.exec = func(_ string, cmd []string, _ environ.Stdio) int {
		if isHurl(cmd) {
			cancel()
		}
		return 0
	}
	err := parallelTest(2).run(ctx, tc.tb.s)
	if err == nil || !strings.Contains(err.Error(), "interrupted at") {
		t.Fatalf("err = %v, want it interrupted", err)
	}
	if run := onlyRun(t, tc.tb.s.Home); run.Status != history.Aborted {
		t.Errorf("run %+v, want it aborted", run)
	}
	out := tc.tb.s.stdout.(*bytes.Buffer).String()
	if strings.Count(out, " stays up\n") != 2 {
		t.Errorf("stdout:\n%s", out)
	}
}

// TestParallel_UpFails: a copy that does not come up ends the run before a
// suite runs, and is named with the command that removes it.
func TestParallel_UpFails(t *testing.T) {
	tc := newParallelCase(t, standManifest, noReset("01.s", "02.s"))
	tc.d.errs = map[string]error{"Provision " + secondID: errors.New("boom")}
	out, _, err := tc.run(t, parallelTest(2))
	if err == nil || err.Error() != "start "+secondID+": boom" {
		t.Fatalf("err = %v", err)
	}
	if ran := tc.ran(); len(ran) != 0 {
		t.Errorf("ran %v, want nothing", ran)
	}
	if !strings.Contains(out, firstID+" stays up\n") ||
		!strings.HasSuffix(out, secondID+" did not come up\n"+
			"Remove it with: stend down --name default--2\n"+
			"Remove all of them with: stend down\n") {
		t.Errorf("stdout:\n%s", out)
	}
	if run := onlyRun(t, tc.tb.s.Home); run.Status != history.Aborted {
		t.Errorf("run %+v, want it aborted", run)
	}
}

// TestParallel_Refused: a number of copies out of bounds is an error before
// anything starts.
func TestParallel_Refused(t *testing.T) {
	tests := []struct {
		name   string
		yaml   string
		args   []string
		stderr string
	}{
		{name: "zero", args: []string{"--parallel", "0"},
			stderr: "--parallel 0: want a number of copies from 1 to 8"},
		{name: "too many", args: []string{"--parallel", "9"},
			stderr: "--parallel 9: want a number of copies from 1 to 8"},
		{name: "manifest", yaml: "parallel: 0\n",
			stderr: "stend.yaml:6: parallel: 0: want a number of copies"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeProject(t, root, map[string]string{
				".stend/stend.yaml": standManifest + tt.yaml})
			r := runStend(t, root, nil, append([]string{"test"},
				tt.args...)...)
			if r.code != 1 || !strings.Contains(r.stderr, tt.stderr) {
				t.Errorf("exit %d, stderr %q, want %q", r.code, r.stderr,
					tt.stderr)
			}
		})
	}
}

// TestLineWriter: lines come whole, each with the prefix; flush ends a line
// that has no end.
func TestLineWriter(t *testing.T) {
	var buf bytes.Buffer
	l := &lineWriter{mu: &sync.Mutex{}, w: &buf, prefix: "[b] "}
	for _, s := range []string{"one", " more\ntwo\nth", "ree"} {
		if n, err := io.WriteString(l, s); n != len(s) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", s, n, err)
		}
	}
	if got, want := buf.String(), "[b] one more\n[b] two\n"; got != want {
		t.Errorf("before flush %q, want %q", got, want)
	}
	l.flush()
	l.flush()
	if got, want := buf.String(),
		"[b] one more\n[b] two\n[b] three\n"; got != want {
		t.Errorf("after flush %q, want %q", got, want)
	}
}
