package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/history"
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
	var failed filesFailed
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
			"Remove it with: stend down --name default--2\n") {
		t.Errorf("stdout:\n%s", out)
	}
	if run := onlyRun(t, tc.tb.s.Home); run.Status != history.Aborted {
		t.Errorf("run %+v, want it aborted", run)
	}
}

// TestParallel_Refused: a number of copies out of bounds and --report are
// errors before anything starts.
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
		{name: "report", args: []string{"--parallel", "2", "--report"},
			stderr: "reports of a parallel run are not built yet"},
		{name: "report with the manifest", yaml: "parallel: 2\n",
			args:   []string{"--report"},
			stderr: "add --parallel 1"},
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
