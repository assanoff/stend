package cli

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/coverage"
	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/manifest"
)

// testCase is a project that stend test works on: its stand is the copy
// name, whose sidecar is a fake, and it has one test file.
type testCase struct {
	root string
	id   string
	ev   *events
	d    *fakeDriver
	tb   *testbed
}

// newTestCase makes the project with the manifest yaml and the test file;
// with up its stand runs already, else Provision starts it.
func newTestCase(t *testing.T, yaml, file, name string, up bool) *testCase {
	t.Helper()
	ev := newEvents(t)
	srv := newSidecar(t, ev, http.StatusOK)
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/stend.yaml":     yaml,
		"tests/01.s/" + file:    "",
		"tests/01.s/suite.conf": "before = none\n",
	})
	tc := &testCase{root: root, ev: ev,
		id: environ.StandID("orders-api", name)}
	tc.tb = manifestBed(t, root, ev, srv)
	tc.d = tc.tb.d
	if !up {
		tc.d.services = map[string][]environ.Service{}
	} else {
		tc.d.services = map[string][]environ.Service{
			tc.id: standServices(srv.addr())}
	}
	hook := tc.d.hook
	tc.d.hook = func(method string, args []string) {
		switch method {
		case "Provision":
			ev.add("up")
			tc.d.services[tc.id] = standServices(srv.addr())
		default:
			hook(method, args)
		}
	}
	return tc
}

// run runs stend test c and returns its stdout and stderr.
func (tc *testCase) run(t *testing.T, c *testCommand) (string, string,
	error) {
	t.Helper()
	out, errOut := tc.tb.s.stdout, tc.tb.s.stderr
	err := c.run(context.Background(), tc.tb.s)
	return out.(interface{ String() string }).String(),
		errOut.(interface{ String() string }).String(), err
}

// calls returns the calls of the driver that are method.
func (tc *testCase) calls(method string) []string {
	var out []string
	for _, c := range tc.d.calls {
		if strings.HasPrefix(c, method+" ") {
			out = append(out, c)
		}
	}
	return out
}

// lastLines are what stend test ends with for the stand head.
func lastLines(head, addr, down string) string {
	return head + " stays up\n" +
		"  UI   http://" + addr + "\n" +
		"  app  http://127.0.0.1:49154\n" +
		"Remove it with: " + down + "\n"
}

// TestTest_NotUp: a stand that is not up is brought up, then tested; the
// run is in the history, and the output ends with where the stand is.
func TestTest_NotUp(t *testing.T) {
	tc := newTestCase(t, standManifest, "01.a.hurl", "", false)
	out, errOut, err := tc.run(t, &testCommand{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"up", "hurl tests/01.s/01.a.hurl"}
	if got := tc.ev.list(t, tc.root); !slices.Equal(got, want) {
		t.Errorf("events %q, want %q", got, want)
	}
	services := tc.d.services[tc.id]
	if len(services) < 2 {
		t.Fatalf("services %v, want the application and the sidecar", services)
	}
	addr, _ := services[1].Addr(8081)
	wantOut := "SUITE: passed=1 failed=0 (files=1)\n" +
		lastLines(tc.id, addr, "stend down")
	if out != wantOut {
		t.Errorf("stdout:\n%s\nwant:\n%s", out, wantOut)
	}
	if strings.Contains(errOut, "building it again") {
		t.Errorf("stderr of a first start:\n%s", errOut)
	}
	runs := runs(t, tc.tb.s.Home)
	if len(runs) != 1 || runs[0].Status != history.Passed {
		t.Errorf("runs %+v: want one that passed", runs)
	}
}

// TestTest_Up: a stand that is up is built again with what it was started
// with; --no-build leaves it as it runs.
func TestTest_Up(t *testing.T) {
	tests := []struct {
		name    string
		noBuild bool
		up      bool
		events  []string
		errOut  string
	}{
		{name: "rebuilt", up: true,
			events: []string{"up", "hurl tests/01.s/01.a.hurl"},
			errOut: "stend-orders-api is up: building it again"},
		{name: "no build", up: true, noBuild: true,
			events: []string{"hurl tests/01.s/01.a.hurl"},
			errOut: "--no-build: testing stend-orders-api as it runs"},
		{name: "no build of a stand that is down", noBuild: true,
			events: []string{"up", "hurl tests/01.s/01.a.hurl"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tc := newTestCase(t, standManifest+"coverage: {}\n",
				"01.a.hurl", "", tt.up)
			env, err := tc.tb.s.find("")
			if err != nil {
				t.Fatal(err)
			}
			env.FixedPorts, env.Cover = true, false
			if err := env.SaveStarted(); err != nil {
				t.Fatal(err)
			}
			_, errOut, err := tc.run(t, &testCommand{NoBuild: tt.noBuild})
			if err != nil {
				t.Fatal(err)
			}
			if got := tc.ev.list(t, tc.root); !slices.Equal(got, tt.events) {
				t.Errorf("events %q, want %q", got, tt.events)
			}
			if !strings.Contains(errOut, tt.errOut) {
				t.Errorf("stderr %q, want %q", errOut, tt.errOut)
			}
			// the flags of the last up stay while the stand is up only
			if i := slices.IndexFunc(tc.d.calls, func(c string) bool {
				return strings.HasPrefix(c, "Provision ")
			}); i >= 0 {
				got := tc.d.envs[i]
				if got.FixedPorts != tt.up || got.Cover == tt.up {
					t.Errorf("FixedPorts %v, Cover %v", got.FixedPorts,
						got.Cover)
				}
			}
		})
	}
}

// gitSource names sources that no directory of this machine is known for.
const gitSource = "source: { git: " +
	"https://git.example.org/shop/orders-api.git }\n"

// TestTest_Source: --source gives the stand its sources from the first
// command of compose, over those of the last stend up, which stay without
// it. --no-build leaves a stand that runs with those it has, and says so.
func TestTest_Source(t *testing.T) {
	old, src := t.TempDir(), t.TempDir()
	tests := []struct {
		name    string
		up      bool // the stand runs, started with the sources old
		source  string
		noBuild bool
		want    string
		errOut  string
	}{
		{name: "not up", source: src, want: src},
		{name: "not up, no build", source: src, noBuild: true, want: src},
		{name: "up", up: true, source: src, want: src},
		{name: "up, without the flag", up: true, want: old},
		{name: "up, no build", up: true, source: src, noBuild: true,
			want: old, errOut: "[WARN] --source " + src + ": not used"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tc := newTestCase(t, standManifest+gitSource, "01.a.hurl", "",
				tt.up)
			// only --source and the record of stend up name a directory
			if tt.up {
				writeProject(t, tc.root, map[string]string{
					".stend/state/envs/default/started.json": `{"source": "` +
						old + `"}`})
			}
			_, errOut, err := tc.run(t, &testCommand{Source: tt.source,
				NoBuild: tt.noBuild})
			if err != nil {
				t.Fatal(err)
			}
			for i, call := range tc.d.calls {
				if got := tc.d.envs[i].Source; got != tt.want {
					t.Errorf("%s: Source %q, want %q", call, got, tt.want)
				}
			}
			if !strings.Contains(errOut, tt.errOut) ||
				tt.errOut == "" && strings.Contains(errOut, "not used") {
				t.Errorf("stderr %q, want %q", errOut, tt.errOut)
			}
		})
	}
}

// TestNoSources: stend up and stend test, of one stand and of copies, fail
// without the sources the stand needs before compose runs, with the words of
// stend check.
func TestNoSources(t *testing.T) {
	const required = "services: { app: { build: " +
		"\"${STEND_SOURCE:?STEND_SOURCE is missing}\" } }\n"
	tests := []struct {
		name, yaml, started string
	}{
		{name: "git", yaml: gitSource},
		{name: "compose files"},
		{name: "record of a failed up", started: "{}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{
				".stend/stend.yaml":  standManifest + tt.yaml,
				"docker-compose.yml": required,
				"tests/01.s/a.hurl":  "",
				"tests/02.s/a.hurl":  "",
			}
			if tt.started != "" {
				files[".stend/state/envs/default/started.json"] = tt.started
			}
			s, _, out := checkStands(t, files, &fakeDocker{})
			if err := (&checkCommand{}).run(t.Context(), s); err == nil {
				t.Fatalf("stend check found no problem:\n%s", out)
			}
			d := s.driver.(*fakeDriver)
			for name, run := range map[string]func(context.Context,
				*stands) error{
				"up":              (&upCommand{}).run,
				"test":            (&testCommand{}).run,
				"test --parallel": parallelTest(2).run,
			} {
				err := run(t.Context(), s)
				if err == nil ||
					!strings.Contains(err.Error(), "--source DIR") ||
					!strings.Contains(out.String(), "- "+err.Error()+"\n") {
					t.Errorf("%s: err = %v, want that of stend check:\n%s",
						name, err, out)
				}
			}
			if len(d.calls) != 0 {
				t.Errorf("calls %q, want none", d.calls)
			}
		})
	}
}

// TestTest_Coverage: the application restarts for the coverage report, and
// hurl writes its report, only with --report.
func TestTest_Coverage(t *testing.T) {
	for _, report := range []bool{false, true} {
		tc := newTestCase(t, standManifest+"source: .\ncoverage: {}\n",
			"01.a.hurl", "", true)
		writeProject(t, tc.root, map[string]string{
			".stend/state/envs/default/covdata/covmeta.1": ""})
		stream := reportTar(t)
		tc.d.exec = func(_ string, cmd []string, s environ.Stdio) int {
			if cmd[0] == "tar" {
				_, _ = s.Stdout.Write(stream)
			}
			return 0
		}
		built := false
		tc.tb.s.buildCoverage = func(coverage.Options) (coverage.Summary,
			error) {
			built = true
			return coverage.Summary{}, nil
		}
		c := &testCommand{NoBuild: true,
			Report: report}
		_, errOut, err := tc.run(t, c)
		if err != nil {
			t.Fatal(err)
		}
		stopped := len(tc.calls("Stop")) > 0
		if built != report || stopped != report {
			t.Errorf("--report %v: built %v, stopped %v\n%s", report, built,
				stopped, errOut)
		}
		if strings.Contains(errOut, "coverage: skipped") == report {
			t.Errorf("--report %v: stderr:\n%s", report, errOut)
		}
		index := filepath.Join(tc.root, ".stend", "state", "report",
			"index.html")
		if hurl.FileExists(index) != report {
			t.Errorf("--report %v: report there: %v", report, !report)
		}
	}
}

// TestTest_CoverageOff: a stand that stend up started without the coverage of
// the manifest says so, and how to turn it on, when a report is asked for; a
// manifest without coverage has nothing to say.
func TestTest_CoverageOff(t *testing.T) {
	const off = "stend-orders-api was started without coverage, stend up turns it on"
	for _, tt := range []struct{ name, manifest, want, open string }{
		{"in the manifest", "coverage: {}\n", "[INFO] coverage: no report: " + off + "\n", off},
		{"not in the manifest", "", "", "stend suite writes it when the manifest has coverage"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tc := newTestCase(t, standManifest+tt.manifest, "01.a.hurl", "", true)
			env, err := tc.tb.s.find("")
			if err != nil {
				t.Fatal(err)
			}
			env.Cover = false
			if err := env.SaveStarted(); err != nil {
				t.Fatal(err)
			}
			stream := reportTar(t)
			tc.d.exec = func(_ string, cmd []string, s environ.Stdio) int {
				if cmd[0] == "tar" {
					_, _ = s.Stdout.Write(stream)
				}
				return 0
			}
			_, errOut, err := tc.run(t, &testCommand{NoBuild: true, Report: true})
			if err != nil {
				t.Fatal(err)
			}
			_, line, _ := strings.Cut(errOut, "[INFO] coverage: ")
			if line != "" {
				line = "[INFO] coverage: " + line
			}
			if line != tt.want {
				t.Errorf("about coverage %q, want %q; stderr:\n%s", line, tt.want, errOut)
			}
			err = openCmd("", "coverage").run(t.Context(), tc.tb.s)
			if err == nil || !strings.Contains(err.Error(), "("+tt.open+")") {
				t.Errorf("stend open coverage: %v, want %q", err, tt.open)
			}
		})
	}
}

// TestTest_Name: --name brings up and tests a copy of the stand.
func TestTest_Name(t *testing.T) {
	tc := newTestCase(t, standManifest, "01.a.hurl", "b", false)
	out, _, err := tc.run(t,
		&testCommand{Name: "b"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Provision stend-orders-api_b"}
	if got := tc.calls("Provision"); !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
	for _, line := range []string{"stend-orders-api_b stays up\n",
		"Remove it with: stend down --name b\n"} {
		if !strings.Contains(out, line) {
			t.Errorf("stdout %q, want %q", out, line)
		}
	}
}

// TestTest_Failed: a failed file ends stend test as it ends stend suite,
// after the lines of where the stand is.
func TestTest_Failed(t *testing.T) {
	tc := newTestCase(t, standManifest, "01.bad.hurl", "", true)
	out, _, err := tc.run(t, &testCommand{})
	var failed filesFailedError
	if !errors.As(err, &failed) || failed != 1 {
		t.Fatalf("err = %v, want 1 file failed", err)
	}
	if !strings.HasSuffix(out, "Remove it with: stend down\n") {
		t.Errorf("stdout:\n%s", out)
	}
	runs := runs(t, tc.tb.s.Home)
	if len(runs) != 1 || runs[0].Status != history.Failed {
		t.Errorf("runs %+v: want one that failed", runs)
	}
}

// TestTest_UpFails: a stand that does not start ends the run aborted and
// prints no addresses.
func TestTest_UpFails(t *testing.T) {
	tc := newTestCase(t, standManifest, "01.a.hurl", "", false)
	tc.d.errs = map[string]error{"Provision": errors.New("boom")}
	out, _, err := tc.run(t, &testCommand{})
	if err == nil || err.Error() != "boom" || out != "" {
		t.Fatalf("err = %v, stdout %q", err, out)
	}
	runs := runs(t, tc.tb.s.Home)
	if len(runs) != 1 || runs[0].Status != history.Aborted {
		t.Errorf("runs %+v: want one aborted", runs)
	}
}

// TestTest_Busy: a stand on which a run is running is not rebuilt.
func TestTest_Busy(t *testing.T) {
	tc := newTestCase(t, standManifest, "01.a.hurl", "", true)
	tc.tb.open(t, "")
	rec, err := startRecord(context.Background(), tc.tb.tg)
	if err != nil {
		t.Fatal(err)
	}
	defer rec.finish(t.Context(), nil, "", "")
	_, _, err = tc.run(t, &testCommand{})
	if !errors.Is(err, history.ErrConflict) {
		t.Fatalf("err = %v, want a conflict", err)
	}
	if len(tc.d.calls) != 0 {
		t.Errorf("calls %q, want none", tc.d.calls)
	}
}

// TestTest_NoManifest: without a manifest there is no stand to bring up.
func TestTest_NoManifest(t *testing.T) {
	for _, off := range []string{"", "0"} {
		t.Setenv(manifest.ManifestVar, off)
		d := &fakeDriver{}
		s, _, _ := testStands(t, t.TempDir(), d)
		err := (&testCommand{}).run(context.Background(), s)
		if err == nil || !strings.Contains(err.Error(), "stend init") ||
			!strings.Contains(err.Error(), "stend suite") {
			t.Errorf("STEND_MANIFEST=%s: err = %v", off, err)
		}
		if len(d.calls) != 0 {
			t.Errorf("calls %q, want none", d.calls)
		}
	}
}

// TestDownHint: from outside the project the command names it.
func TestDownHint(t *testing.T) {
	root := filepath.Join(t.TempDir(), "orders-api")
	writeProject(t, root, map[string]string{".stend/stend.yaml": minimal})
	s, _, _ := testStands(t, root, &fakeDriver{})
	env, err := s.find("")
	if err != nil {
		t.Fatal(err)
	}
	old := startDir
	t.Cleanup(func() { startDir = old })
	for dir, want := range map[string]string{
		root:               "stend down",
		filepath.Dir(root): "stend -C " + root + " down",
	} {
		startDir = dir
		if got := downHint(env); got != want {
			t.Errorf("from %s: %q, want %q", dir, got, want)
		}
	}
}
