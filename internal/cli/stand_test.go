package cli

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/assanoff/stend/internal/coverage"
	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/manifest"
)

// events is the log of what a test of a stand did, in order: the commands
// make and hurl run, the truncates of the querier and the calls of the
// driver, one a line. The fake make and hurl, other processes, write to it
// too.
type events struct {
	mu   sync.Mutex
	path string
}

func newEvents(t *testing.T) *events {
	return &events{path: filepath.Join(t.TempDir(), "events")}
}

func (e *events) add(line string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	f, err := os.OpenFile(e.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		panic(err)
	}
	defer func() { _ = f.Close() }()
	_, _ = fmt.Fprintln(f, line)
}

// list returns the events so far, those of make and hurl in root as
// makeEvent gives them.
func (e *events) list(t *testing.T, root string) []string {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	data, err := os.ReadFile(e.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for line := range strings.Lines(string(data)) {
		out = append(out, makeEvent(strings.TrimSuffix(line, "\n"), root))
	}
	return out
}

// makeEvent returns the event of a command of the fake make or hurl, whose
// arguments are separated by tabs: remigrate, app-env <vars>, app-env
// reset, or that of hurlEvent. Other lines are events already.
func makeEvent(line, root string) string {
	f := strings.Split(line, "\t")
	switch {
	case f[0] == "hurl":
		return hurlEvent(f[1:], root)
	case f[0] != "make" || len(f) < 4 || f[1] != "-C" || f[2] != root:
		return line
	case f[3] == "remigrate":
		return "remigrate"
	case f[3] == "app-env-reset":
		return "app-env reset"
	case f[3] == "app-env-set" && len(f) == 5:
		return "app-env " + strings.TrimPrefix(f[4], "ENV=")
	}
	return line
}

// hurlEvent returns "hurl <file> <variables>" of the arguments of hurl: the
// file relative to root, when root is set, and the values of --variable in
// their order.
func hurlEvent(args []string, root string) string {
	ev := []string{"hurl"}
	var vars []string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--test", "--verbose", "--color":
		case "--jobs", "--variables-file", "--report-html", "--report-json",
			"--report-junit":
			i++
		case "--variable":
			i++
			vars = append(vars, args[i])
		default:
			if root != "" && filepath.IsAbs(a) {
				a, _ = filepath.Rel(root, a)
			}
			ev = append(ev, filepath.ToSlash(a))
		}
	}
	return strings.Join(append(ev, vars...), " ")
}

// badFile tells whether hurl fails the file: its name holds "bad".
func badFile(args []string) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		return strings.HasSuffix(a, ".hurl") &&
			strings.Contains(filepath.Base(a), "bad")
	})
}

// fakeTools puts a make and a hurl on PATH that log their arguments to ev,
// separated by tabs: make exits with $FAKE_MAKE_CODE, hurl with 4 for a
// file named *bad*.hurl.
func fakeTools(t *testing.T, ev *events) {
	t.Helper()
	bin := t.TempDir()
	log := `{ printf '%s' "${0##*/}"; printf '\t%s' "$@"; printf '\n'; } ` +
		`>>'` + ev.path + "'\n"
	writeProject(t, bin, map[string]string{
		"make": "#!/bin/sh\n" + log + `exit "${FAKE_MAKE_CODE:-0}"` + "\n",
		"hurl": "#!/bin/sh\n" + log +
			`for a; do case "${a##*/}" in *bad*.hurl) exit 4;; esac; done` +
			"\n",
	})
	for _, name := range []string{"make", "hurl"} {
		if err := os.Chmod(filepath.Join(bin, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// sidecar is the API of a stend for the tests of the stands: the querier
// adds its truncates to ev and answers querier; the live progress is kept.
type sidecar struct {
	*httptest.Server
	mu    sync.Mutex
	steps []hurl.Progress
}

func newSidecar(t *testing.T, ev *events, querier int) *sidecar {
	t.Helper()
	s := &sidecar{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,
		r *http.Request) {
		switch r.URL.Path {
		case "/api/querier":
			var body struct {
				Tables  []string `json:"tables"`
				Restart bool     `json:"restart_identity"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("querier body: %v", err)
			}
			op := "truncate"
			if body.Restart {
				op = "truncate-restart"
			}
			ev.add(op + " " + strings.Join(body.Tables, ","))
			w.WriteHeader(querier)
		case "/api/hurl/progress":
			var p hurl.Progress
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				t.Errorf("progress body: %v", err)
			}
			s.mu.Lock()
			s.steps = append(s.steps, p)
			s.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// progress returns the live progress posted so far.
func (s *sidecar) progress() []hurl.Progress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.steps)
}

// addr returns the address of the sidecar's API, host:port.
func (s *sidecar) addr() string {
	return s.Listener.Addr().String()
}

// standManifest is the manifest of the stand the suites run in: the
// application, and its remigrate.
const standManifest = minimal + `reset:
  remigrate:
    - { service: app, run: orders-api migrate reset }
`

// standServices are the services of a running stand whose sidecar's API is
// at addr.
func standServices(addr string) []environ.Service {
	return []environ.Service{
		{Name: "app", State: "running", Ports: []environ.Port{
			{Target: 8080, Protocol: "tcp", Addr: "127.0.0.1:49154"}}},
		{Name: "stend", State: "running", Health: "healthy",
			Ports: []environ.Port{
				{Target: 8081, Protocol: "tcp", Addr: addr}}},
	}
}

// driverEvent returns the event of a call of the driver of a stand: hurl
// as hurlEvent gives it, remigrate, app-env <vars>, app-env reset, stop
// and start of a service, exec of other commands; "" for the calls that
// only look or clean up.
func driverEvent(method string, args []string) string {
	switch {
	case method == "Exec" && len(args) > 4 && args[1] == "sh" &&
		args[2] == "-c" && args[4] == "hurl":
		return hurlEvent(args[5:], "")
	case method == "Exec" && slices.Equal(args, []string{"app", "sh", "-e",
		"-c", "orders-api migrate reset"}):
		return "remigrate"
	case method == "Exec" && (args[1] == "rm" || args[1] == "tar"):
		return ""
	case method == "Exec":
		return "exec " + strings.Join(args, " ")
	case method == "Restart" && slices.Equal(args, []string{"app"}):
		return "app-env reset"
	case method == "Restart" && args[0] == "app":
		return "app-env " + strings.Join(args[1:], " ")
	case method == "Stop" || method == "Start" || method == "Restart":
		return strings.ToLower(method) + " " + strings.Join(args, " ")
	}
	return ""
}

// standDriver returns the driver of the stand id that runs with the
// sidecar srv: its calls go to ev, and hurl fails a file named *bad*.hurl.
func standDriver(ev *events, srv *sidecar, id string) *fakeDriver {
	d := &fakeDriver{
		services: map[string][]environ.Service{id: standServices(srv.addr())},
	}
	d.exec = func(_ string, cmd []string, _ environ.Stdio) int {
		if badFile(cmd) {
			return 4
		}
		return 0
	}
	d.hook = func(method string, args []string) {
		if e := driverEvent(method, args); e != "" {
			ev.add(e)
		}
	}
	return d
}

// testbed is a project ready to test, and how to test it.
type testbed struct {
	tg  *target
	url string      // of --url
	d   *fakeDriver // of a manifest
	s   *stands     // of a manifest
	out *bytes.Buffer
	err *bytes.Buffer
}

// noStands fails the test: a project without a manifest needs no stands.
func noStands(t *testing.T) func() (*stands, error) {
	return func() (*stands, error) {
		t.Error("stands of a project without a manifest")
		return nil, errors.New("no stands")
	}
}

// open opens the testbed: the target of the working directory, its output
// kept.
func (tb *testbed) open(t *testing.T, name string) {
	t.Helper()
	newStands := noStands(t)
	if tb.s != nil {
		newStands = func() (*stands, error) { return tb.s, nil }
	}
	tg, err := findTarget(name, newStands)
	if err != nil {
		t.Fatal(err)
	}
	tb.out, tb.err = &bytes.Buffer{}, &bytes.Buffer{}
	tg.stdout, tg.stderr = tb.out, tb.err
	tb.tg = tg
}

// makeBed returns the testbed of the project in root without a manifest:
// make and hurl are fakes that log to ev, the stend is srv.
func makeBed(t *testing.T, root string, ev *events, srv *sidecar) *testbed {
	t.Setenv(manifest.ManifestVar, "")
	fakeTools(t, ev)
	t.Chdir(root)
	return &testbed{url: srv.URL}
}

// manifestBed returns the testbed of the project in root with
// standManifest: the stand runs, its sidecar's API is srv, the driver logs
// to ev. --url names no stend: the stand's own one has to be used.
func manifestBed(t *testing.T, root string, ev *events,
	srv *sidecar) *testbed {
	t.Setenv(manifest.ManifestVar, "")
	if !hurl.FileExists(filepath.Join(root, ".stend", "stend.yaml")) {
		writeProject(t, root,
			map[string]string{".stend/stend.yaml": standManifest})
	}
	d := standDriver(ev, srv, "stend-orders-api")
	s, _, _ := testStands(t, root, d)
	t.Chdir(root)
	return &testbed{url: "http://127.0.0.1:1", d: d, s: s}
}

// testbeds are the two implementations of a stand, over which the suites
// run.
var testbeds = []struct {
	name string
	new  func(t *testing.T, root string, ev *events, srv *sidecar) *testbed
}{
	{"make", makeBed},
	{"manifest", manifestBed},
}

// writeTests writes files under tests/ of root.
func writeTests(t *testing.T, root string, files map[string]string) {
	t.Helper()
	tests := make(map[string]string, len(files))
	for name, body := range files {
		tests["tests/"+name] = body
	}
	writeProject(t, root, tests)
}

// suiteTable are the suites both stands run, with what the run does.
var suiteTable = []struct {
	name           string
	files          map[string]string // under tests/
	events         []string
	passed, failed int
}{
	{
		name: "resets",
		files: map[string]string{
			"01.s/01.a.hurl":  "",
			"01.s/02.b.hurl":  "",
			"01.s/suite.conf": "between = truncate:users\n",
			"02.t/01.a.hurl":  "",
			"02.t/suite.conf": "before = truncate-restart:orders, items\n",
			"03.n/01.a.hurl":  "",
			"03.n/02.b.hurl":  "",
			"03.n/suite.conf": "before = none\nbetween = none\n",
			"04.u/01.a.hurl":  "",
			"04.u/suite.conf": "before = recreate\n",
		},
		events: []string{
			"remigrate",
			"hurl tests/01.s/01.a.hurl",
			"truncate users",
			"hurl tests/01.s/02.b.hurl",
			"truncate-restart orders,items",
			"hurl tests/02.t/01.a.hurl",
			"hurl tests/03.n/01.a.hurl",
			"hurl tests/03.n/02.b.hurl",
			// an unknown strategy falls back to remigrate
			"remigrate",
			"hurl tests/04.u/01.a.hurl",
		},
		passed: 6,
	},
	{
		name: "matrix",
		files: map[string]string{
			"01.m/01.a.hurl": "",
			"01.m/02.b.hurl": "",
			"01.m/suite.conf": "before = none\n[matrix]\nlocale = en, kk\n" +
				"channel = push\n",
		},
		events: []string{
			"hurl tests/01.m/01.a.hurl locale=en channel=push",
			"hurl tests/01.m/02.b.hurl locale=en channel=push",
			"hurl tests/01.m/01.a.hurl locale=kk channel=push",
			"hurl tests/01.m/02.b.hurl locale=kk channel=push",
		},
		passed: 4,
	},
	{
		name: "application env",
		files: map[string]string{
			"01.e/01.a.hurl": "",
			"01.e/suite.conf": "env = FLAG\n[matrix]\nFLAG = on, off\n" +
				"locale = en\n",
			"02.p/01.a.hurl":  "",
			"02.p/suite.conf": "before = none\n",
		},
		events: []string{
			"app-env FLAG=on",
			"remigrate",
			"hurl tests/01.e/01.a.hurl locale=en",
			"app-env FLAG=off",
			"remigrate",
			"hurl tests/01.e/01.a.hurl locale=en",
			"app-env reset",
			"hurl tests/02.p/01.a.hurl",
		},
		passed: 3,
	},
	{
		name: "empty matrix values",
		files: map[string]string{
			"01.e/01.a.hurl": "",
			"01.e/suite.conf": "before = none\nenv = FLAG\n[matrix]\n" +
				"FLAG = \"\", on\nlocale = \"\"\n",
		},
		events: []string{
			"app-env FLAG=",
			"hurl tests/01.e/01.a.hurl locale=",
			"app-env FLAG=on",
			"hurl tests/01.e/01.a.hurl locale=",
			"app-env reset",
		},
		passed: 2,
	},
	{
		name: "failed files",
		files: map[string]string{
			"01.f/01.bad.hurl": "",
			"01.f/02.a.hurl":   "",
			"01.f/suite.conf":  "before = none\n",
		},
		events: []string{
			"hurl tests/01.f/01.bad.hurl",
			"hurl tests/01.f/02.a.hurl",
		},
		passed: 1, failed: 1,
	},
}

// TestSuite_Stands runs one table of suites by both stands: make, as
// without a manifest, and the stand of a manifest. The resets, the matrix
// and the application env come in the same order, the live progress goes
// to the stend of the stand, and the result is the same.
func TestSuite_Stands(t *testing.T) {
	for _, tt := range suiteTable {
		for _, bed := range testbeds {
			t.Run(tt.name+"/"+bed.name, func(t *testing.T) {
				ev := newEvents(t)
				srv := newSidecar(t, ev, http.StatusOK)
				root := t.TempDir()
				writeTests(t, root, tt.files)
				tb := bed.new(t, root, ev, srv)
				tb.open(t, "")

				err := (&suiteCommand{URL: tb.url}).
					run(context.Background(), tb.tg)

				if tt.failed == 0 && err != nil {
					t.Fatal(err)
				}
				want := fmt.Sprintf("%d file(s) failed", tt.failed)
				if tt.failed > 0 && (err == nil || err.Error() != want) {
					t.Fatalf("err = %v, want %s", err, want)
				}
				if got := ev.list(t, tb.tg.root); !slices.Equal(got,
					tt.events) {
					t.Errorf("events:\n%s\nwant:\n%s",
						strings.Join(got, "\n"), strings.Join(tt.events, "\n"))
				}
				summary := fmt.Sprintf("SUITE: passed=%d failed=%d (files=%d)\n",
					tt.passed, tt.failed, tt.passed+tt.failed)
				if tb.out.String() != summary {
					t.Errorf("stdout %q, want %q", tb.out, summary)
				}
				steps := srv.progress()
				n := len(steps)
				if n < 2 || steps[0].Type != hurl.ProgressStart ||
					steps[0].Total != tt.passed+tt.failed ||
					steps[n-1].Type != hurl.ProgressEnd || steps[n-1].Aborted {
					t.Errorf("progress %+v: want the run from start to end",
						steps)
				}
			})
		}
	}
}

// TestSuite_FailingReset: a reset that fails stops the run of both stands
// before the files of its suite, and the run ends aborted.
func TestSuite_FailingReset(t *testing.T) {
	files := map[string]string{
		"01.s/01.a.hurl":  "",
		"01.s/02.b.hurl":  "",
		"01.s/suite.conf": "between = truncate:users\n",
	}
	tests := []struct {
		name    string
		querier int
		fail    func(t *testing.T, tb *testbed)
		events  []string
		want    map[string]string // by testbed
	}{
		{
			name: "remigrate", querier: http.StatusOK,
			fail: func(t *testing.T, tb *testbed) {
				if tb.d == nil {
					t.Setenv("FAKE_MAKE_CODE", "2")
					return
				}
				exec := tb.d.exec
				tb.d.exec = func(service string, cmd []string,
					s environ.Stdio) int {
					if service == "app" {
						return 3
					}
					return exec(service, cmd, s)
				}
			},
			events: []string{"remigrate"},
			want: map[string]string{
				"make": `reset before="remigrate" (01.s): exit status 2`,
				"manifest": `reset before="remigrate" (01.s): ` +
					".stend/stend.yaml:5: reset.remigrate[0]: orders-api " +
					"migrate reset in app: exit status 3",
			},
		},
		{
			name: "querier", querier: http.StatusInternalServerError,
			fail:   func(*testing.T, *testbed) {},
			events: []string{"remigrate", "hurl tests/01.s/01.a.hurl", "truncate users"},
			want: map[string]string{
				"make": `reset between="truncate:users" (01.s): truncate ` +
					"[users]: querier 500: ",
				"manifest": `reset between="truncate:users" (01.s): ` +
					"truncate [users]: querier 500: ",
			},
		},
	}
	for _, tt := range tests {
		for _, bed := range testbeds {
			t.Run(tt.name+"/"+bed.name, func(t *testing.T) {
				ev := newEvents(t)
				srv := newSidecar(t, ev, tt.querier)
				root := t.TempDir()
				writeTests(t, root, files)
				tb := bed.new(t, root, ev, srv)
				tt.fail(t, tb)
				tb.open(t, "")

				err := (&suiteCommand{URL: tb.url}).
					run(context.Background(), tb.tg)

				if want := tt.want[bed.name]; err == nil ||
					err.Error() != want {
					t.Fatalf("err = %v, want %s", err, want)
				}
				if got := ev.list(t, tb.tg.root); !slices.Equal(got,
					tt.events) {
					t.Errorf("events %q, want %q", got, tt.events)
				}
				if tb.out.Len() != 0 {
					t.Errorf("stdout %q", tb.out)
				}
				steps := srv.progress()
				if n := len(steps); n < 2 || !steps[n-1].Aborted {
					t.Errorf("progress %+v: want the run ended aborted", steps)
				}
			})
		}
	}
}

// TestSuite_NotUp: a suite against a stand that is not up, or whose
// sidecar or application does not run, stops before anything runs, and
// says how to start it.
func TestSuite_NotUp(t *testing.T) {
	boom := errors.New("boom")
	running := func(addr string) []environ.Service {
		return standServices(addr)
	}
	tests := []struct {
		name     string
		cmdName  string
		services func(addr string) []environ.Service
		err      error
		want     string
	}{
		{
			name:     "no containers",
			services: func(string) []environ.Service { return nil },
			want:     "the stand stend-orders-api is not up: stend up starts it",
		},
		{
			name: "copy", cmdName: "b",
			services: func(string) []environ.Service { return nil },
			want: "the stand stend-orders-api_b is not up: stend up --name b " +
				"starts it",
		},
		{
			name: "sidecar exited",
			services: func(addr string) []environ.Service {
				s := running(addr)
				s[1].State, s[1].ExitCode = "exited", 1
				return s
			},
			want: "stend of the stand stend-orders-api is exited (1): stend up " +
				"starts it again",
		},
		{
			name: "no application",
			services: func(addr string) []environ.Service {
				return running(addr)[1:]
			},
			want: "app of the stand stend-orders-api has no container: stend up " +
				"starts it",
		},
		{
			name: "port not published",
			services: func(addr string) []environ.Service {
				s := running(addr)
				s[1].Ports = nil
				return s
			},
			want: "the port 8081 of stend of the stand stend-orders-api is not " +
				"published on this machine: publish it in the compose files",
		},
		{
			name: "another checkout",
			err: &compose.ForeignError{ID: "stend-orders-api",
				Dir: "/home/u/other"},
			want: "orders-api",
		},
		{name: "driver fails", err: boom, want: "boom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := newEvents(t)
			srv := newSidecar(t, ev, http.StatusOK)
			root := t.TempDir()
			writeTests(t, root, map[string]string{"01.s/01.a.hurl": ""})
			tb := manifestBed(t, root, ev, srv)
			id := "stend-orders-api"
			if tt.cmdName != "" {
				id += "_" + tt.cmdName
			}
			if tt.services != nil {
				tb.d.services = map[string][]environ.Service{
					id: tt.services(srv.addr())}
			}
			if tt.err != nil {
				tb.d.errs = map[string]error{"Services": tt.err}
			}
			tb.open(t, tt.cmdName)

			err := (&suiteCommand{Name: tt.cmdName}).run(context.Background(), tb.tg)

			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if tt.err != nil && !errors.Is(err, tt.err) {
				t.Errorf("err = %v, want it to wrap %v", err, tt.err)
			}
			if want := []string{"Services " + id}; !slices.Equal(tb.d.calls,
				want) {
				t.Errorf("calls %q, want %q", tb.d.calls, want)
			}
			if steps := srv.progress(); len(steps) != 0 {
				t.Errorf("progress %+v of a run that did not start", steps)
			}
		})
	}
}

// TestSuite_NoRemigrate: suites that reset by remigrate need
// reset.remigrate in the manifest, before anything runs; suites that do
// not run without it.
func TestSuite_NoRemigrate(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name: "needed",
			files: map[string]string{
				"01.a/01.a.hurl":  "", // remigrate is the default
				"02.b/01.a.hurl":  "", // between of one file never runs
				"02.b/suite.conf": "before = none\nbetween = remigrate\n",
				"03.c/01.a.hurl":  "",
				"03.c/02.b.hurl":  "",
				"03.c/suite.conf": "before = none\nbetween = remigrate\n",
				"04.d/01.a.hurl":  "",
				"04.d/suite.conf": "before = truncate:users\n",
			},
			want: ".stend/stend.yaml: reset.remigrate: not set, and 01.a, " +
				"03.c reset the database by remigrate, which is the " +
				"default of before: set the commands that recreate it, or " +
				"set before and between to none or truncate:<tables> in " +
				"suite.conf",
		},
		{
			name: "not needed",
			files: map[string]string{
				"01.a/01.a.hurl":  "",
				"01.a/02.b.hurl":  "",
				"01.a/suite.conf": "before = none\nbetween = truncate:t\n",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := newEvents(t)
			srv := newSidecar(t, ev, http.StatusOK)
			root := t.TempDir()
			writeProject(t, root, map[string]string{
				".stend/stend.yaml": minimal})
			writeTests(t, root, tt.files)
			tb := manifestBed(t, root, ev, srv)
			tb.open(t, "")

			err := (&suiteCommand{}).run(context.Background(), tb.tg)

			if tt.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || err.Error() != tt.want {
				t.Fatalf("err = %v, want %s", err, tt.want)
			}
			if len(tb.d.calls) != 0 {
				t.Errorf("calls %q", tb.d.calls)
			}
		})
	}
}

// reportPage is the index.html that stend makes of the report of reportTar.
const reportPage = "<html><tbody>\n        <tr>a</tr>\n\n        " +
	"</tbody></html>"

// reportTar returns a tar stream of the report that the first run of hurl
// wrote in the sidecar.
func reportTar(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for name, body := range map[string]string{
		"./1/index.html":  "<html><tbody><tr>a</tr></tbody></html>",
		"./1/report.json": `[{"filename":"a"}]`,
	} {
		err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644,
			Size: int64(len(body)), Typeflag: tar.TypeReg})
		if err == nil {
			_, err = io.WriteString(tw, body)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestSuite_Manifest: in a copy of the stand hurl runs in the sidecar with
// the vars of the manifest before the matrix and the vars.env of the suite
// as the sidecar sees it; the report comes into the copy's report
// directory; the run's directory in the sidecar is removed at the end.
func TestSuite_Manifest(t *testing.T) {
	ev := newEvents(t)
	srv := newSidecar(t, ev, http.StatusOK)
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/stend.yaml": minimal + `dir: e2e
vars: { host: "app:8080", a_first: "1" }
`,
		"e2e/tests/01.s/01.a.hurl":  "",
		"e2e/tests/01.s/vars.env":   "host=localhost:8080\n",
		"e2e/tests/01.s/suite.conf": "before = none\n[matrix]\nlocale = en\n",
	})
	tb := manifestBed(t, root, ev, srv)
	tb.d.services = map[string][]environ.Service{
		"stend-orders-api_b": standServices(srv.addr())}
	stream := reportTar(t)
	var args []string
	tb.d.exec = func(_ string, cmd []string, s environ.Stdio) int {
		switch cmd[0] {
		case "tar":
			_, _ = s.Stdout.Write(stream)
		case "sh":
			args = cmd[4:]
		}
		return 0
	}
	tb.open(t, "b")

	err := (&suiteCommand{Report: true}).run(context.Background(), tb.tg)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"hurl tests/01.s/01.a.hurl a_first=1 host=app:8080 " +
		"locale=en"}
	if got := ev.list(t, tb.tg.root); !slices.Equal(got, want) {
		t.Errorf("events %q, want %q", got, want)
	}
	if !slices.Contains(args, "tests/01.s/vars.env") {
		t.Errorf("hurl args %q: want the vars.env of the suite", args)
	}
	report := filepath.Join(root, ".stend", "state", "envs", "b", "report")
	if !hurl.FileExists(filepath.Join(report, "index.html")) {
		t.Errorf("no report in %s", report)
	}
	wantOut := "[REPORT] HTML report: file://" +
		filepath.Join(report, "index.html") +
		"\nSUITE: passed=1 failed=0 (files=1)\n"
	if tb.out.String() != wantOut {
		t.Errorf("stdout:\n%s\nwant:\n%s", tb.out, wantOut)
	}
	if want := "[INFO] Stand: stend-orders-api_b, stend at http://" + srv.addr() +
		"\n"; !strings.Contains(tb.err.String(), want) {
		t.Errorf("stderr %q, want %q", tb.err, want)
	}
	last := tb.d.calls[len(tb.d.calls)-1]
	if !strings.HasPrefix(last, "Exec stend-orders-api_b stend rm -rf /tmp/") {
		t.Errorf("last call %q: want the run's directory removed", last)
	}
}

// TestSuite_AppEnvFails: an application that does not come back with its
// env stops the run of the stand.
func TestSuite_AppEnvFails(t *testing.T) {
	ev := newEvents(t)
	srv := newSidecar(t, ev, http.StatusOK)
	root := t.TempDir()
	writeTests(t, root, map[string]string{
		"01.e/01.a.hurl":  "",
		"01.e/suite.conf": "before = none\nenv = FLAG\n[matrix]\nFLAG = on\n",
	})
	tb := manifestBed(t, root, ev, srv)
	tb.d.errs = map[string]error{"Restart": errors.New("app is unhealthy")}
	tb.open(t, "")

	err := (&suiteCommand{}).run(context.Background(), tb.tg)

	want := "app-env-set [FLAG=on] (01.e): app is unhealthy"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %s", err, want)
	}
}

// TestSuite_Interrupted: Ctrl-C during a file of a stand with coverage
// stops hurl in the sidecar and the run: the files after it do not run,
// coverage is skipped, and the run's directory in the sidecar is removed.
func TestSuite_Interrupted(t *testing.T) {
	ev := newEvents(t)
	srv := newSidecar(t, ev, http.StatusOK)
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/stend.yaml": minimal + "source: src\ncoverage: {}\n",
		"src/go.mod":        "module orders-api\n",
	})
	writeProject(t, filepath.Join(root, ".stend", "state", "envs", "default",
		"covdata"), map[string]string{"covmeta.1": ""})
	writeTests(t, root, map[string]string{
		"01.s/01.a.hurl": "", "01.s/02.b.hurl": "",
		"01.s/suite.conf": "before = none\n"})
	tb := manifestBed(t, root, ev, srv)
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

	file := filepath.Join(root, "tests", "01.s", "01.a.hurl")
	if want := "interrupted at " + file; err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %s", err, want)
	}
	events := ev.list(t, tb.tg.root)
	if len(events) == 0 || events[0] != "hurl tests/01.s/01.a.hurl" ||
		slices.Contains(events, "hurl tests/01.s/02.b.hurl") ||
		slices.Contains(events, "stop app") {
		t.Errorf("events %q: want the first file alone, no coverage", events)
	}
	var stopped bool
	for _, c := range tb.d.calls {
		stopped = stopped || strings.Contains(c, ".stop")
	}
	if !stopped {
		t.Errorf("calls %q: want the stop of hurl", tb.d.calls)
	}
	last := tb.d.calls[len(tb.d.calls)-1]
	if !strings.HasPrefix(last, "Exec stend-orders-api stend rm -rf /tmp/") {
		t.Errorf("last call %q: want the run's directory removed", last)
	}
}

// TestSuite_AppEnvBack: a run that stops within a matrix, by an error or a
// Ctrl-C, gives the application its own environment back: the next run would
// test it with that of the variant.
func TestSuite_AppEnvBack(t *testing.T) {
	const refused = "app refused FLAG=on"
	tests := []struct {
		name   string
		stop   string // the event at which it stops: a Ctrl-C at hurl
		err    string
		events []string
	}{
		{"interrupted", "hurl", "interrupted at ", []string{"app-env FLAG=on",
			"hurl tests/01.e/01.a.hurl", "app-env reset"}},
		{"app does not start", "set", refused, []string{"app-env FLAG=on",
			"app-env reset"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := newEvents(t)
			srv := newSidecar(t, ev, http.StatusOK)
			root := t.TempDir()
			writeTests(t, root, map[string]string{"01.e/01.a.hurl": "",
				"01.e/suite.conf": "before = none\nenv = FLAG\n" +
					"[matrix]\nFLAG = on, off\n"})
			tb := manifestBed(t, root, ev, srv)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			events := tb.d.hook
			tb.d.hook = func(method string, args []string) {
				events(method, args)
				if method == "Restart" && tt.stop == "set" {
					tb.d.errs = nil
					if len(args) > 1 {
						tb.d.errs = map[string]error{
							"Restart": errors.New(refused)}
					}
				}
			}
			tb.d.exec = func(_ string, cmd []string, _ environ.Stdio) int {
				if isHurl(cmd) && tt.stop == "hurl" {
					cancel()
				}
				return 0
			}
			tb.open(t, "")
			err := (&suiteCommand{}).run(ctx, tb.tg)
			if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Fatalf("err = %v, want %q", err, tt.err)
			}
			got := slices.DeleteFunc(ev.list(t, tb.tg.root), func(e string) bool {
				return !strings.HasPrefix(e, "app-env ") &&
					!strings.HasPrefix(e, "hurl ") // the stop of hurl
			})
			if !slices.Equal(got, tt.events) {
				t.Errorf("events %q, want %q", got, tt.events)
			}
			if strings.Contains(tb.err.String(), "[WARN] app-env-reset") {
				t.Errorf("stderr:\n%s\nwant no warning", tb.err)
			}
		})
	}
}

// TestResetAppEnv_Bounded: the restart after a Ctrl-C does not hold up the
// exit for ever.
func TestResetAppEnv_Bounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		start := time.Now()
		err := resetAppEnv(ctx, hangingStand{})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
		if got := time.Since(start); got != appEnvTimeout {
			t.Errorf("took %v, want %v", got, appEnvTimeout)
		}
	})
}

// hangingStand is a stand whose application never gets ready.
type hangingStand struct{ testedStand }

func (hangingStand) appEnv(ctx context.Context, _ []string) error {
	<-ctx.Done()
	return ctx.Err()
}

// TestOpenTests: a run of tests gives the application its own environment
// back when a run that was killed left another, and refuses a sidecar that
// has not the test files of the project. The commands that run no tests do
// neither.
func TestOpenTests(t *testing.T) {
	open := func(t *testing.T, prepare func(tb *testbed, root string),
		openIt func(tg *target) error) (*testbed, []string, error) {
		t.Helper()
		ev := newEvents(t)
		srv := newSidecar(t, ev, http.StatusOK)
		root := t.TempDir()
		tb := manifestBed(t, root, ev, srv)
		prepare(tb, root)
		tb.open(t, "")
		err := openIt(tb.tg)
		return tb, ev.list(t, tb.tg.root), err
	}
	openTests := func(tg *target) error {
		_, err := tg.openTests(t.Context())
		return err
	}
	openStand := func(tg *target) error {
		_, err := tg.openStand(t.Context())
		return err
	}
	left := func(_ *testbed, root string) {
		writeProject(t, root, map[string]string{
			".stend/state/envs/default/env-app.yml": "services: {}\n"})
	}
	replaced := func(tb *testbed, _ string) {
		services := tb.d.services["stend-orders-api"]
		i := slices.IndexFunc(services, func(sv environ.Service) bool {
			return sv.Name == "stend"
		})
		services[i].Replaced = []string{"mocks", "tests"}
	}

	tb, events, err := open(t, left, openTests)
	if err != nil || !slices.Equal(events, []string{"app-env reset"}) ||
		!strings.Contains(tb.err.String(), "[WARN] app has the environment "+
			"of a matrix of an earlier run\n") {
		t.Errorf("left environment: err = %v, events %q, stderr:\n%s", err,
			events, tb.err)
	}
	_, events, err = open(t, left, openStand)
	if err != nil || len(events) != 0 {
		t.Errorf("openStand: err = %v, events %q, want none", err, events)
	}
	_, events, err = open(t, replaced, openTests)
	const want = "mocks/, tests/ of the project replaced since the stand " +
		"stend-orders-api started, and stend still has the old state: " +
		"stend up takes the new one"
	if err == nil || err.Error() != want || len(events) != 0 {
		t.Errorf("replaced directories: err = %v, events %q, want %q", err,
			events, want)
	}
	if _, _, err = open(t, replaced, openStand); err != nil {
		t.Errorf("openStand with replaced directories: %v", err)
	}

	// the manifest that stend up started the stand with, and another one
	for _, changed := range []bool{false, true} {
		started := func(_ *testbed, root string) {
			m, err := manifest.Load(manifest.Paths{Root: root})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := m.Expand(os.LookupEnv); err != nil {
				t.Fatal(err)
			}
			if changed {
				m.Stend.Aliases = append(m.Stend.Aliases, "prices")
			}
			if err := (&environ.Env{Manifest: m}).SaveStarted(); err != nil {
				t.Fatal(err)
			}
		}
		tb, _, err := open(t, started, openTests)
		const warning = "[WARN] the manifest is not the one stend-orders-api " +
			"was started with: stend up applies the change\n"
		if err != nil || strings.Contains(tb.err.String(), warning) != changed {
			t.Errorf("manifest changed %v: err = %v, stderr:\n%s", changed,
				err, tb.err)
		}
	}
}

// TestSuite_AppEnvResetFails: an application that does not come back with
// its own environment after a matrix stops the run.
func TestSuite_AppEnvResetFails(t *testing.T) {
	ev := newEvents(t)
	srv := newSidecar(t, ev, http.StatusOK)
	root := t.TempDir()
	writeTests(t, root, map[string]string{
		"01.e/01.a.hurl":  "",
		"01.e/suite.conf": "before = none\nenv = FLAG\n[matrix]\nFLAG = on\n",
		"02.n/01.a.hurl":  "",
		"02.n/suite.conf": "before = none\n",
	})
	tb := manifestBed(t, root, ev, srv)
	events := tb.d.hook
	tb.d.hook = func(method string, args []string) {
		events(method, args)
		if method == "Restart" && slices.Equal(args, []string{"app"}) {
			tb.d.errs = map[string]error{"Restart": errors.New("app is " +
				"unhealthy")}
		}
	}
	tb.open(t, "")

	err := (&suiteCommand{}).run(context.Background(), tb.tg)

	want := "app-env-reset (01.e): app is unhealthy"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %s", err, want)
	}
	wantEvents := []string{"app-env FLAG=on", "hurl tests/01.e/01.a.hurl",
		"app-env reset"}
	if got := ev.list(t, tb.tg.root); !slices.Equal(got, wantEvents) {
		t.Errorf("events %q, want %q: no suite after the failure", got,
			wantEvents)
	}
}

// TestSuite_CloseFails: a sidecar that cannot remove the run's directory
// gets a warning; the result of the run stands.
func TestSuite_CloseFails(t *testing.T) {
	ev := newEvents(t)
	srv := newSidecar(t, ev, http.StatusOK)
	root := t.TempDir()
	writeTests(t, root, map[string]string{
		"01.s/01.a.hurl": "", "01.s/suite.conf": "before = none\n"})
	tb := manifestBed(t, root, ev, srv)
	tb.d.exec = func(_ string, cmd []string, s environ.Stdio) int {
		if cmd[0] == "rm" {
			_, _ = io.WriteString(s.Stderr, "rm: read-only file system\n")
			return 1
		}
		return 0
	}
	tb.open(t, "")

	if err := (&suiteCommand{}).run(context.Background(),
		tb.tg); err != nil {
		t.Fatal(err)
	}
	if want := "[WARN] "; !strings.Contains(tb.err.String(), want) ||
		!strings.Contains(tb.err.String(), "read-only file system") {
		t.Errorf("stderr:\n%s\nwant a warning of the failed rm", tb.err)
	}
	if !strings.Contains(tb.out.String(), "SUITE: passed=1 failed=0") {
		t.Errorf("stdout:\n%s", tb.out)
	}
}

// TestSuite_Coverage: after the run of a stand with coverage the
// application is stopped and started, so that it writes its counters, and
// the report is built into coverage/ of the report directory; its problems
// are warnings.
func TestSuite_Coverage(t *testing.T) {
	boom := errors.New("boom")
	stopping := "[INFO] coverage: stopping and starting app, so that it " +
		"writes its counters\n"
	tests := []struct {
		name     string
		manifest string
		meta     bool // the application runs with coverage
		bad      bool // a file fails
		errs     map[string]error
		buildErr error
		events   []string
		out      string // after the summary; %s is the project
		errOut   string
	}{
		{
			name:     "report",
			manifest: "source: src\ncoverage: {}\n", meta: true,
			events: []string{"hurl tests/01.s/01.a.hurl", "stop app",
				"start app"},
			out: "COVERAGE: 50.0% of statements (1/2) in 1 files\n" +
				"[REPORT] file://%s/.stend/state/report/coverage/index.html\n",
			errOut: stopping,
		},
		{
			name:     "failed suite",
			manifest: "source: src\ncoverage: {}\n", meta: true, bad: true,
			events: []string{"hurl tests/01.s/01.bad.hurl", "stop app",
				"start app"},
			out: "COVERAGE: 50.0% of statements (1/2) in 1 files\n" +
				"[REPORT] file://%s/.stend/state/report/coverage/index.html\n",
			errOut: stopping,
		},
		{
			name:     "without coverage",
			manifest: "source: src\n", meta: true,
			events: []string{"hurl tests/01.s/01.a.hurl"},
		},
		{
			name:     "no counters",
			manifest: "source: src\ncoverage: {}\n",
			events:   []string{"hurl tests/01.s/01.a.hurl"},
			errOut: "[INFO] coverage: no counters in " +
				"%s/.stend/state/envs/default/covdata: the application " +
				"runs without coverage\n",
		},
		{
			name:     "no sources",
			manifest: "coverage: {}\n", meta: true,
			events: []string{"hurl tests/01.s/01.a.hurl"},
			errOut: "[WARN] coverage: the report needs the sources of the " +
				"application: set source in .stend/stend.yaml, or " +
				"sources.orders-api in config.yaml of stend's home\n",
		},
		{
			name:     "sources not found",
			manifest: "source: nowhere\ncoverage: {}\n", meta: true,
			events: []string{"hurl tests/01.s/01.a.hurl"},
			errOut: "[WARN] coverage: the report needs the sources of the " +
				"application: .stend/stend.yaml:3: source: %s/nowhere: no " +
				"such directory\n",
		},
		{
			name:     "stop fails",
			manifest: "source: src\ncoverage: {}\n", meta: true,
			errs:   map[string]error{"Stop": boom},
			events: []string{"hurl tests/01.s/01.a.hurl", "stop app"},
			errOut: stopping + "[WARN] coverage: boom\n",
		},
		{
			name:     "start fails",
			manifest: "source: src\ncoverage: {}\n", meta: true,
			errs: map[string]error{"Start": boom},
			events: []string{"hurl tests/01.s/01.a.hurl", "stop app",
				"start app"},
			errOut: stopping + "[WARN] coverage: boom\n",
		},
		{
			name:     "build fails",
			manifest: "source: src\ncoverage: {}\n", meta: true,
			buildErr: boom,
			events: []string{"hurl tests/01.s/01.a.hurl", "stop app",
				"start app"},
			errOut: stopping + "[WARN] coverage: boom\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := newEvents(t)
			srv := newSidecar(t, ev, http.StatusOK)
			root := t.TempDir()
			file := "01.s/01.a.hurl"
			if tt.bad {
				file = "01.s/01.bad.hurl"
			}
			writeProject(t, root, map[string]string{
				".stend/stend.yaml": minimal + tt.manifest,
				"src/go.mod":        "module orders-api\n",
			})
			writeTests(t, root, map[string]string{
				file: "", "01.s/suite.conf": "before = none\n"})
			covdata := filepath.Join(root, ".stend", "state", "envs",
				"default", "covdata")
			if tt.meta {
				writeProject(t, covdata, map[string]string{"covmeta.1": ""})
			}
			tb := manifestBed(t, root, ev, srv)
			tb.d.errs = tt.errs
			var got []coverage.Options
			tb.s.buildCoverage = func(o coverage.Options) (coverage.Summary, error) {
				got = append(got, o)
				return coverage.Summary{Statements: 2, Covered: 1, Files: 1,
						IndexPath: filepath.Join(o.OutDir, "index.html")},
					tt.buildErr
			}
			tb.open(t, "")

			err := (&suiteCommand{}).run(context.Background(), tb.tg)

			if !tt.bad && err != nil {
				t.Fatal(err)
			}
			if tt.bad && err == nil {
				t.Fatal("a failed file: no error")
			}
			if events := ev.list(t, tb.tg.root); !slices.Equal(events,
				tt.events) {
				t.Errorf("events %q, want %q", events, tt.events)
			}
			_, summary, _ := strings.Cut(tb.out.String(), "(files=1)\n")
			if want := strings.ReplaceAll(tt.out, "%s", root); summary !=
				want {
				t.Errorf("stdout after the summary:\n%s\nwant:\n%s",
					summary, want)
			}
			errOut := tb.err.String()
			_, errOut, _ = strings.Cut(errOut, "\n[INFO] Running ")
			_, errOut, _ = strings.Cut(errOut, "\n")
			if want := strings.ReplaceAll(tt.errOut, "%s", root); errOut !=
				want {
				t.Errorf("stderr after the run:\n%s\nwant:\n%s", errOut, want)
			}
			if len(got) == 0 {
				return
			}
			want := coverage.Options{
				DataDirs: []string{covdata},
				SrcDir:   filepath.Join(root, "src"),
				OutDir: filepath.Join(root, ".stend", "state", "report",
					"coverage"),
				Title: "orders-api",
			}
			if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
				t.Errorf("coverage report %+v, want %+v", got, want)
			}
		})
	}
}

// TestRun_Stands: stend run runs a suite by both stands, without resets:
// with a manifest from the project's root too, where the suite is found in
// tests/ of its dir.
func TestRun_Stands(t *testing.T) {
	for _, bed := range testbeds {
		t.Run(bed.name, func(t *testing.T) {
			ev := newEvents(t)
			srv := newSidecar(t, ev, http.StatusOK)
			root := t.TempDir()
			writeTests(t, root, map[string]string{
				"01.s/01.a.hurl":   "",
				"01.s/02.bad.hurl": "",
				"01.s/suite.conf":  "[matrix]\nlocale = en, kk\n",
			})
			tb := bed.new(t, root, ev, srv)
			tb.open(t, "")
			cmd := &runCommand{}
			cmd.Args.Path = "01.s"

			err := cmd.run(context.Background(), tb.tg)

			if err == nil || err.Error() != "2/4 runs failed" {
				t.Fatalf("err = %v, want 2/4 runs failed", err)
			}
			want := []string{
				"hurl tests/01.s/01.a.hurl locale=en",
				"hurl tests/01.s/02.bad.hurl locale=en",
				"hurl tests/01.s/01.a.hurl locale=kk",
				"hurl tests/01.s/02.bad.hurl locale=kk",
			}
			if got := ev.list(t, tb.tg.root); !slices.Equal(got, want) {
				t.Errorf("events %q, want %q", got, want)
			}
			if steps := srv.progress(); len(steps) != 0 {
				t.Errorf("progress %+v: stend run does not report", steps)
			}
		})
	}
}

// TestRun_Manifest: stend run finds a suite in tests/ of the manifest's
// dir, runs with the vars of the manifest in the copy it names, and says
// when the stand is not up.
func TestRun_Manifest(t *testing.T) {
	ev := newEvents(t)
	srv := newSidecar(t, ev, http.StatusOK)
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/stend.yaml":        minimal + "dir: e2e\nvars: { host: app }\n",
		"e2e/tests/01.s/01.a.hurl": "",
	})
	tb := manifestBed(t, root, ev, srv)
	tb.d.services = map[string][]environ.Service{
		"stend-orders-api_b": standServices(srv.addr())}
	tb.open(t, "b")
	for _, path := range []string{"01.s", "tests/01.s",
		"tests/01.s/01.a.hurl", "01.s/01.a.hurl"} {
		cmd := &runCommand{Report: true}
		cmd.Args.Path = path
		if err := cmd.run(context.Background(), tb.tg); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	want := slices.Repeat([]string{"hurl tests/01.s/01.a.hurl host=app"}, 4)
	if got := ev.list(t, tb.tg.root); !slices.Equal(got, want) {
		t.Errorf("events %q, want %q", got, want)
	}

	tb.d.services = nil
	cmd := &runCommand{}
	cmd.Args.Path = "01.s"
	err := cmd.run(context.Background(), tb.tg)
	want1 := "the stand stend-orders-api_b is not up: stend up --name b starts it"
	if err == nil || err.Error() != want1 {
		t.Errorf("err = %v, want %s", err, want1)
	}
}

// TestRun_ManifestErrors: a file hurl in the sidecar cannot run, outside
// the directories it mounts or with the sidecar stopped, is an error of
// that file, counted as failed; the run goes on.
func TestRun_ManifestErrors(t *testing.T) {
	ev := newEvents(t)
	srv := newSidecar(t, ev, http.StatusOK)
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/stend.yaml":        minimal + "dir: e2e\n",
		"e2e/tests/01.s/01.a.hurl": "",
		"e2e/env/x.hurl":           "",
	})
	tb := manifestBed(t, root, ev, srv)
	tb.open(t, "")

	cmd := &runCommand{}
	cmd.Args.Path = filepath.Join(root, "e2e", "env", "x.hurl")
	err := cmd.run(context.Background(), tb.tg)
	if err == nil || err.Error() != "1/1 runs failed" {
		t.Errorf("err = %v, want 1/1 runs failed", err)
	}
	want := "[ERROR] " + cmd.Args.Path + " is not in tests/, mocks/ or " +
		"scenarios/ of " + filepath.Join(root, "e2e")
	if !strings.Contains(tb.err.String(), want) {
		t.Errorf("stderr:\n%s\nwant %q", tb.err, want)
	}

	// the sidecar stops during the run
	tb.err.Reset()
	tb.d.errs = map[string]error{"Exec": fmt.Errorf("stend of the stand "+
		"stend-orders-api is %w", environ.ErrNotRunning)}
	cmd.Args.Path = "01.s"
	err = cmd.run(context.Background(), tb.tg)
	if err == nil || err.Error() != "1/1 runs failed" {
		t.Errorf("err = %v, want 1/1 runs failed", err)
	}
	want = "[ERROR] stend of the stand stend-orders-api is not running"
	if !strings.Contains(tb.err.String(), want) {
		t.Errorf("stderr:\n%s\nwant %q", tb.err, want)
	}
}

func TestResolveHurlPath(t *testing.T) {
	cwd, root := t.TempDir(), t.TempDir()
	writeProject(t, cwd, map[string]string{
		"tests/01.c/01.a.hurl": "",
		"x.hurl":               "",
		"tests/02.e/x":         "",
	})
	writeProject(t, root, map[string]string{
		"tests/01.r/01.a.hurl": "",
		"tests/01.r/02.b.hurl": "",
		"y.hurl":               "",
	})
	t.Chdir(cwd)
	r := func(p string) string { return filepath.Join(root, p) }
	tests := []struct {
		path, root string
		files      []string
		dir        string
		err        string
	}{
		{path: "x.hurl", files: []string{"x.hurl"}},
		{path: "01.c", files: []string{"tests/01.c/01.a.hurl"},
			dir: "tests/01.c"},
		{path: "./tests/01.c/", files: []string{"tests/01.c/01.a.hurl"},
			dir: "./tests/01.c/"},
		{path: "01.r", err: `no .hurl file or suite directory found: "01.r"`},
		{path: "02.e", err: "no *.hurl files in tests/02.e"},
		{path: "01.r", root: root, files: []string{r("tests/01.r/01.a.hurl"),
			r("tests/01.r/02.b.hurl")}, dir: r("tests/01.r")},
		{path: "tests/01.r", root: root, files: []string{
			r("tests/01.r/01.a.hurl"), r("tests/01.r/02.b.hurl")},
			dir: r("tests/01.r")},
		{path: "y.hurl", root: root, files: []string{r("y.hurl")}},
		// a file named like a suite, in tests/ of root
		{path: "01.r/02.b.hurl", root: root,
			files: []string{r("tests/01.r/02.b.hurl")}},
		{path: "01.r/02.b.hurl",
			err: `no .hurl file or suite directory found: "01.r/02.b.hurl"`},
		// the working directory comes first
		{path: "01.c", root: root, files: []string{"tests/01.c/01.a.hurl"},
			dir: "tests/01.c"},
		{path: r("y.hurl"), root: root, files: []string{r("y.hurl")}},
		{path: "/nowhere", root: root,
			err: `no .hurl file or suite directory found: "/nowhere"`},
	}
	for _, tt := range tests {
		files, dir, err := resolveHurlPath(tt.path, tt.root)
		if tt.err != "" {
			if err == nil || err.Error() != tt.err {
				t.Errorf("%s in %q: err = %v, want %s", tt.path, tt.root,
					err, tt.err)
			}
			continue
		}
		if err != nil || !slices.Equal(files, tt.files) || dir != tt.dir {
			t.Errorf("%s in %q = %q, %q, %v; want %q, %q", tt.path, tt.root,
				files, dir, err, tt.files, tt.dir)
		}
	}
}

func TestFindTarget(t *testing.T) {
	project := t.TempDir()
	writeProject(t, project, map[string]string{
		".stend/stend.yaml": minimal + "dir: e2e\nreport: out\n",
		"e2e/tests/.keep":   "",
	})
	plain := t.TempDir()
	broken := t.TempDir()
	writeProject(t, broken, map[string]string{".stend/stend.yaml": "x: 1\n"})
	tests := []struct {
		name, dir, cmdName, manifestVar string
		root, report                    string // relative to dir
		manifest                        bool
		err                             string
	}{
		{name: "no manifest", dir: plain, root: ".", report: "report"},
		{name: "manifest", dir: project, root: "e2e", report: "out",
			manifest: true},
		{name: "in its dir", dir: filepath.Join(project, "e2e", "tests"),
			root: "../../e2e", report: "../../out", manifest: true},
		{name: "copy", dir: project, cmdName: "b", root: "e2e",
			report: ".stend/state/envs/b/report", manifest: true},
		{name: "on", dir: project, manifestVar: "1", root: "e2e",
			report: "out", manifest: true},
		{name: "off", dir: project, manifestVar: "0", root: ".",
			report: "report"},
		{name: "off with false", dir: project, manifestVar: "false",
			root: ".", report: "report"},
		{name: "off with a copy", dir: project, manifestVar: "0",
			cmdName: "b", err: "--name b: STEND_MANIFEST=0 turns " +
				".stend/stend.yaml off, and with it the copies of its stand"},
		{name: "copy without a manifest", dir: plain, cmdName: "b",
			err: "--name b: " + plain + ": no .stend/stend.yaml here or " +
				"above: only the stand of a manifest has copies"},
		{name: "bad variable", dir: plain, manifestVar: "off",
			err: "STEND_MANIFEST=off: set 0 to test the project without " +
				".stend/stend.yaml, or 1"},
		{name: "bad copy name", dir: project, cmdName: "B",
			err: `--name "B": use lowercase letters`},
		{name: "broken manifest", dir: broken,
			err: `.stend/stend.yaml:1: unknown key "x"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(manifest.ManifestVar, tt.manifestVar)
			t.Chdir(tt.dir)
			d := &fakeDriver{}
			s, _, _ := testStands(t, tt.dir, d)
			newStands := noStands(t)
			if tt.manifest || tt.err != "" {
				newStands = func() (*stands, error) { return s, nil }
			}

			tg, err := findTarget(tt.cmdName, newStands)

			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			abs := func(p string) string { return filepath.Join(tt.dir, p) }
			report := tg.report
			if !tt.manifest {
				report = abs(report) // relative to the working directory
			}
			if tg.root != abs(tt.root) || report != abs(tt.report) {
				t.Errorf("root %s, report %s; want %s, %s", tg.root,
					tg.report, abs(tt.root), abs(tt.report))
			}
			if (tg.env != nil) != tt.manifest {
				t.Fatalf("stand %v, want one %v", tg.env, tt.manifest)
			}
			if tt.manifest && (tg.env.Name != tt.cmdName ||
				tg.env.Manifest.Project != "orders-api") {
				t.Errorf("stand %s", tg.env.ID())
			}
			if tt.manifest && tg.testsRoot() != tg.root ||
				!tt.manifest && tg.testsRoot() != "" {
				t.Errorf("testsRoot %q", tg.testsRoot())
			}
			if len(d.calls) != 0 {
				t.Errorf("calls %q: finding the target asks no driver",
					d.calls)
			}
		})
	}
}

// TestFindTarget_Untrusted: a manifest of another user that Find refuses
// stops suite, run, report and coverage with an error that also names
// STEND_MANIFEST=0, which tests the project without it.
func TestFindTarget_Untrusted(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	untrusted := fmt.Errorf("%w: /srv/shared/.stend/stend.yaml belongs to "+
		"bob (uid 1001), not to you or root", manifest.ErrUntrusted)
	orig := findPaths
	t.Cleanup(func() { findPaths = orig })
	calls := 0
	findPaths = func(string) (manifest.Paths, error) {
		calls++
		return manifest.Paths{}, untrusted
	}

	t.Setenv(manifest.ManifestVar, "")
	_, err := findTarget("", noStands(t))
	if !errors.Is(err, manifest.ErrUntrusted) {
		t.Fatalf("err = %v, want ErrUntrusted", err)
	}
	want := untrusted.Error() + "; or set STEND_MANIFEST=0 to test the " +
		"project without .stend/stend.yaml"
	if err.Error() != want {
		t.Errorf("err = %q, want %q", err, want)
	}

	t.Setenv(manifest.ManifestVar, "0")
	calls = 0
	tg, err := findTarget("", noStands(t))
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 || tg.env != nil || tg.root != dir {
		t.Errorf("STEND_MANIFEST=0: %d finds, stand %v, root %s; want the "+
			"directory without a manifest", calls, tg.env, tg.root)
	}
}

func TestCoverageReportOptions(t *testing.T) {
	project := t.TempDir()
	writeProject(t, project, map[string]string{
		".stend/stend.yaml": minimal + "source: src\ncoverage: {}\n",
		"src/go.mod":        "",
	})
	nosrc := t.TempDir()
	writeProject(t, nosrc, map[string]string{".stend/stend.yaml": minimal})
	gone := t.TempDir()
	writeProject(t, gone, map[string]string{
		".stend/stend.yaml": minimal + "source: ../gone-src\n"})
	plain := t.TempDir()
	state := filepath.Join(project, ".stend", "state")
	tests := []struct {
		name string
		dir  string
		cmd  coverageReportCommand
		want coverage.Options
		err  string
	}{
		{
			name: "no manifest", dir: plain,
			cmd: coverageReportCommand{Src: "/src/orders-api"},
			want: coverage.Options{DataDirs: []string{"report/coverage/data"},
				SrcDir: "/src/orders-api", OutDir: "report/coverage",
				Title: "orders-api"},
		},
		{
			name: "no manifest, flags", dir: plain,
			cmd: coverageReportCommand{Data: "d", Src: "s", Out: "o", Title: "t"},
			want: coverage.Options{DataDirs: []string{"d"}, SrcDir: "s", OutDir: "o",
				Title: "t"},
		},
		{
			name: "no manifest, no --src", dir: plain,
			err: "the required flag `--src' was not specified",
		},
		{
			name: "manifest", dir: project,
			want: coverage.Options{
				DataDirs: []string{filepath.Join(state, "envs", "default", "covdata")},
				SrcDir:   filepath.Join(project, "src"),
				OutDir:   filepath.Join(state, "report", "coverage"),
				Title:    "orders-api"},
		},
		{
			name: "copy", dir: project, cmd: coverageReportCommand{Name: "b"},
			want: coverage.Options{
				DataDirs: []string{filepath.Join(state, "envs", "b", "covdata")},
				SrcDir:   filepath.Join(project, "src"),
				OutDir:   filepath.Join(state, "envs", "b", "report", "coverage"),
				Title:    "orders-api"},
		},
		{
			name: "manifest, flags", dir: project,
			cmd: coverageReportCommand{Data: "d", Src: "s", Out: "o", Title: "t"},
			want: coverage.Options{DataDirs: []string{"d"}, SrcDir: "s", OutDir: "o",
				Title: "t"},
		},
		{
			name: "no sources", dir: nosrc,
			err: "--src: the sources of the application are not known: " +
				"set source in .stend/stend.yaml, or sources.orders-api in " +
				"config.yaml of stend's home",
		},
		{
			name: "sources gone", dir: gone,
			err: "--src: the sources of the application are not known: " +
				".stend/stend.yaml:3: source: ",
		},
		{
			name: "sources gone, --src", dir: gone,
			cmd: coverageReportCommand{Src: "s"},
			want: coverage.Options{
				DataDirs: []string{filepath.Join(gone, ".stend", "state", "envs",
					"default", "covdata")},
				SrcDir: "s",
				OutDir: filepath.Join(gone, ".stend", "state", "report",
					"coverage"),
				Title: "orders-api"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(manifest.ManifestVar, "")
			t.Chdir(tt.dir)
			s, _, _ := testStands(t, tt.dir, &fakeDriver{})
			tg, err := findTarget(tt.cmd.Name, func() (*stands, error) {
				return s, nil
			})
			if err != nil {
				t.Fatal(err)
			}

			got, err := tt.cmd.options(tg)

			if tt.err != "" {
				if err == nil || !strings.HasPrefix(err.Error(), tt.err) {
					t.Fatalf("err = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("options %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

func TestWriteCoverage(t *testing.T) {
	var out, stderr bytes.Buffer
	o := coverage.Options{SrcDir: "/src", OutDir: "/r/coverage"}
	build := func(got coverage.Options) (coverage.Summary, error) {
		if !reflect.DeepEqual(got, o) {
			t.Errorf("options %+v, want %+v", got, o)
		}
		return coverage.Summary{Statements: 3, Covered: 2, Files: 2,
			IndexPath: "/r/coverage/index.html",
			LeftOut:   []string{"m/a", "m/b"}}, nil
	}
	if err := writeCoverage(&out, &stderr, build, o); err != nil {
		t.Fatal(err)
	}
	want := "COVERAGE: 66.7% of statements (2/3) in 2 files\n" +
		"[REPORT] file:///r/coverage/index.html\n"
	if out.String() != want {
		t.Errorf("output %q, want %q", out.String(), want)
	}
	warning := "[WARN] coverage: left out of the report, not among the " +
		"packages of /src: m/a, m/b\n"
	if stderr.String() != warning {
		t.Errorf("stderr %q, want %q", stderr.String(), warning)
	}
	boom := errors.New("boom")
	failing := func(coverage.Options) (coverage.Summary, error) {
		return coverage.Summary{}, boom
	}
	if err := writeCoverage(&out, &stderr, failing, o); !errors.Is(err, boom) {
		t.Errorf("err = %v, want boom", err)
	}
}

// TestReportOpen: report open and coverage open look for the report in report/,
// or with a manifest in the report directory of the stand, and say how to get
// one that is not there.
func TestReportOpen(t *testing.T) {
	t.Setenv("STEND_HOME", t.TempDir())
	t.Setenv(manifest.ManifestVar, "")
	project := t.TempDir()
	writeProject(t, project, map[string]string{".stend/stend.yaml": minimal})
	plain := t.TempDir()
	tests := []struct {
		dir, name, report string
	}{
		{plain, "", filepath.Join(plain, "report")},
		{project, "", filepath.Join(project, ".stend", "state", "report")},
		{project, "b", filepath.Join(project, ".stend", "state", "envs", "b",
			"report")},
	}
	for _, tt := range tests {
		t.Chdir(tt.dir)
		err := (&reportOpenCommand{Name: tt.name}).Execute(nil)
		want := "report not found: " + filepath.Join(tt.report,
			"index.html") + " (run `stend suite --report` first)"
		if err == nil || err.Error() != want {
			t.Errorf("err = %v, want %s", err, want)
		}
		err = (&coverageOpenCommand{Name: tt.name}).Execute(nil)
		want = "coverage report not found: " + filepath.Join(tt.report,
			"coverage", "index.html") + " (run `stend coverage report` first)"
		if err == nil || err.Error() != want {
			t.Errorf("err = %v, want %s", err, want)
		}
	}
}

// TestOpenInBrowser: without a manifest report open and coverage open give
// the opener the path of the report itself, as they did before manifests,
// not a file:// URL, which xdg-open would cut at # and ?.
func TestOpenInBrowser(t *testing.T) {
	t.Setenv("STEND_HOME", t.TempDir())
	t.Setenv(manifest.ManifestVar, "")
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	dir := filepath.Join(t.TempDir(), "run #1 ?a=b %s 100%")
	writeProject(t, dir, map[string]string{"report/index.html": "",
		"report/coverage/index.html": ""})
	t.Chdir(dir)
	var opened [][2]string
	start := startOpener
	t.Cleanup(func() { startOpener = start })
	startOpener = func(opener, arg string) error {
		opened = append(opened, [2]string{opener, arg})
		return nil
	}
	report := filepath.Join(dir, "report", "index.html")

	// no opener installed
	err := (&reportOpenCommand{}).Execute(nil)
	want := fmt.Sprintf("%q not found for opening the report; open it "+
		"manually: file://%s", browser(), report)
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %s", err, want)
	}

	opener := filepath.Join(bin, browser())
	if err := os.WriteFile(opener, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := (&reportOpenCommand{}).Execute(nil); err != nil {
		t.Fatal(err)
	}
	if err := (&coverageOpenCommand{}).Execute(nil); err != nil {
		t.Fatal(err)
	}
	wantOpened := [][2]string{{browser(), report},
		{browser(), filepath.Join(dir, "report", "coverage", "index.html")}}
	if !slices.Equal(opened, wantOpened) {
		t.Errorf("opened %q, want %q", opened, wantOpened)
	}
}

func TestManifestOff(t *testing.T) {
	tests := []struct {
		value string
		off   bool
		err   bool
	}{
		{value: ""},
		{value: "1"},
		{value: "true"},
		{value: "0", off: true},
		{value: "false", off: true},
		{value: "off", err: true},
	}
	for _, tt := range tests {
		t.Setenv(manifest.ManifestVar, tt.value)
		off, err := manifestOff()
		if off != tt.off || (err != nil) != tt.err {
			t.Errorf("%s=%q: off %v, err %v", manifest.ManifestVar, tt.value,
				off, err)
		}
	}
}

// TestSuite_ReportOnce: hurl costs one exec for a file, whatever the number
// of files, and the report is copied out of the sidecar once, at the end of the
// run, also when a reset stops it. A copy that fails is tried again; when
// every attempt fails, a run that ran all its files still prints its totals and
// is recorded by its files, and only then fails.
func TestSuite_ReportOnce(t *testing.T) {
	const noCopy = "copy the report out of the sidecar: tar: exit status 1: "
	tests := []struct {
		name, conf string
		bad        bool // the last file fails
		tarFails   int  // the first copies of the report that fail
		files      int  // that ran
		err        string
		status     history.Status
	}{
		{name: "all files", conf: "before = none\n", bad: true, files: 8,
			err: "1 file(s) failed", status: history.Failed},
		{name: "second copy", conf: "before = none\n", tarFails: 1, files: 8,
			status: history.Passed},
		{name: "failed reset", conf: "before = none\nbetween = remigrate\n",
			files: 1, err: `reset between="remigrate" (01.s): `,
			status: history.Aborted},
		{name: "report not copied", conf: "before = none\n",
			tarFails: reportAttempts, files: 8, err: noCopy,
			status: history.Passed},
		{name: "failed file, report not copied", conf: "before = none\n",
			bad: true, tarFails: reportAttempts, files: 8,
			err: "1 file(s) failed", status: history.Failed},
		{name: "failed reset, report not copied", tarFails: reportAttempts,
			files: 1, conf: "before = none\nbetween = remigrate\n",
			err:    `reset between="remigrate" (01.s): `,
			status: history.Aborted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := newEvents(t)
			srv := newSidecar(t, ev, http.StatusOK)
			root := t.TempDir()
			tree := map[string]string{"01.s/suite.conf": tt.conf}
			var want []string
			for i := range 8 {
				name := fmt.Sprintf("01.s/%02d.a.hurl", i+1)
				if i == 7 && tt.bad {
					name = "01.s/08.bad.hurl"
				}
				tree[name] = ""
				if i < tt.files {
					want = append(want, name)
				}
			}
			writeTests(t, root, tree)
			tb := manifestBed(t, root, ev, srv)
			home := bedHome(t, tb)
			var reports fakeReports
			hurls, tars, others := 0, 0, 0
			tb.d.exec = func(_ string, cmd []string, s environ.Stdio) int {
				switch {
				case isHurl(cmd):
					hurls++
					return reports.run(cmd)
				case cmd[0] == "tar":
					tars++
					if tars <= tt.tarFails {
						return 1
					}
					return reports.tar(cmd, s.Stdout)
				case slices.Contains(cmd, "-e"): // remigrate
					return 1
				}
				others++
				return 0
			}
			tb.open(t, "")
			writeProject(t, tb.tg.report, map[string]string{
				"index.html": "old"})

			c := &suiteCommand{Report: true}
			err := c.run(t.Context(), tb.tg)

			if (err == nil) != (tt.err == "") ||
				err != nil && !strings.HasPrefix(err.Error(), tt.err) {
				t.Fatalf("err = %v, want %q", err, tt.err)
			}
			if got := strings.Count(tb.err.String(),
				"[WARN] report: "+noCopy); got != tt.tarFails ||
				strings.Count(tb.err.String(), "[WARN]") != got {
				t.Errorf("stderr:\n%s\nwant %d warnings of the report",
					tb.err, tt.tarFails)
			}
			copied := tt.tarFails < reportAttempts
			wantOut := ""
			if tt.status != history.Aborted {
				if copied {
					wantOut = "[REPORT] HTML report: file://" + tb.tg.report +
						"/index.html\n"
				}
				failed := 0
				if tt.bad {
					failed = 1
				}
				wantOut += fmt.Sprintf("SUITE: passed=%d failed=%d "+
					"(files=8)\n", 8-failed, failed)
			}
			if got := tb.out.String(); got != wantOut {
				t.Errorf("stdout:\n%s\nwant:\n%s", got, wantOut)
			}
			r := onlyRun(t, home)
			if r.Status != tt.status || !copied &&
				tt.status != history.Aborted && r.Error != noCopy {
				t.Errorf("run %s (%q), want %s", r.Status, r.Error, tt.status)
			}
			if kept := hurl.FileExists(filepath.Join(home, "runs", r.ID,
				"report", "index.html")); kept != copied {
				t.Errorf("the history has a report: %t, want %t", kept, copied)
			}
			wantTars := min(tt.tarFails+1, reportAttempts)
			if hurls != tt.files || tars != wantTars || others != 1 {
				t.Errorf("%d runs of hurl, %d copies of the report and %d "+
					"other commands for %d files; want one run a file, %d "+
					"copies and the cleanup", hurls, tars, others, tt.files,
					wantTars)
			}
			if !copied {
				return
			}
			if got := reported(t, tb.tg.report); !slices.Equal(got, want) {
				t.Errorf("report of %q, want %q", got, want)
			}
		})
	}
}

// TestSaveReport_Attempts: a failed copy of the report is tried again after a
// pause, reportAttempts times in all; a run that is stopped, before the copy
// or during it, does not try again.
func TestSaveReport_Attempts(t *testing.T) {
	tests := []struct {
		name  string
		fails int // the first attempts that fail
		// stop is the attempt during which the run is stopped, 0 before
		// the first and -1 never.
		stop, tars int
		pauses     int
		ok         bool
	}{
		{name: "first", stop: -1, tars: 1, ok: true},
		{name: "last", fails: reportAttempts - 1, stop: -1,
			tars: reportAttempts, pauses: reportAttempts - 1, ok: true},
		{name: "none", fails: reportAttempts, stop: -1, tars: reportAttempts,
			pauses: reportAttempts - 1},
		{name: "stopped before", fails: 1, stop: 0, tars: 1},
		{name: "stopped during", fails: 1, stop: 1, tars: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := newEvents(t)
			tb := manifestBed(t, t.TempDir(), ev,
				newSidecar(t, ev, http.StatusOK))
			tb.open(t, "")
			ms, err := tb.tg.openStand(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var reports fakeReports
				tars := 0
				tb.d.exec = func(_ string, cmd []string,
					s environ.Stdio) int {
					if cmd[0] != "tar" {
						return reports.run(cmd)
					}
					if tars++; tars == tt.stop {
						cancel()
					}
					if tars <= tt.fails {
						return 1
					}
					return reports.tar(cmd, s.Stdout)
				}
				_, _, err := ms.hurl.Run(ctx, hurl.RemoteRun{Report: true,
					Args: []string{"tests/01.s/01.a.hurl"}})
				if err != nil {
					t.Fatal(err)
				}
				if tt.stop == 0 {
					cancel()
				}
				start := time.Now()

				err = ms.saveReport(ctx)

				if (err == nil) != tt.ok || tars != tt.tars {
					t.Errorf("saveReport = %v after %d copies, want %d and "+
						"ok %t", err, tars, tt.tars, tt.ok)
				}
				want := time.Duration(tt.pauses) * reportPause
				if got := time.Since(start); got != want {
					t.Errorf("it took %v, want %v", got, want)
				}
			})
		})
	}
}
