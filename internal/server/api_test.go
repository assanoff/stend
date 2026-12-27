package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/assanoff/skit/dbx"
	"github.com/assanoff/skit/dbx/sqlite"
	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/history"
)

// fakeDriver answers Services by the ID of a stand: the error of errs, or
// the services of services (none: the stand is not up). The other methods
// of environ.Driver are not for the server: they panic.
type fakeDriver struct {
	environ.Driver
	mu       sync.Mutex
	services map[string][]environ.Service
	errs     map[string]error
}

func (d *fakeDriver) Services(_ context.Context,
	env *environ.Env) ([]environ.Service, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.errs[env.ID()]; err != nil {
		return nil, err
	}
	return d.services[env.ID()], nil
}

// upServices are the services of a stand that is up: its sidecar publishes
// its port.
var upServices = []environ.Service{
	{Name: "app", State: "running", Ports: []environ.Port{
		{Target: 8080, Protocol: "tcp", Addr: "127.0.0.1:49154"}}},
	{Name: "stend", State: "running", Health: "healthy",
		Ports: []environ.Port{
			{Target: 8081, Protocol: "tcp", Addr: "127.0.0.1:49153"}}},
}

// newProject writes .stend/stend.yaml of the project name into a new
// directory and returns it.
func newProject(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".stend", "stend.yaml"),
		"project: "+name+"\napp: { service: app, port: 8080 }\n")
	return dir
}

// writeFile writes body to path, making its directory.
func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// call sends method path with body (none when "") to the server s as a
// person's browser does, and returns the answer.
func call(s *Server, method, path, body string) answer {
	req := httptest.NewRequest(method, "http://localhost:7070"+path,
		strings.NewReader(body))
	return serve(s.handler, req)
}

// decodeAs returns the JSON body of a, which must be an answer of status.
func decodeAs[T any](t *testing.T, a answer, status int) T {
	t.Helper()
	var v T
	if a.status != status {
		t.Fatalf("status %d %s, want %d", a.status, a.body, status)
	}
	if ct := a.header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type %q of %s", ct, a.body)
	}
	if err := json.Unmarshal([]byte(a.body), &v); err != nil {
		t.Fatalf("%v: %s", err, a.body)
	}
	return v
}

// wantError checks that a is a JSON error of status that contains msg.
func wantError(t *testing.T, a answer, status int, msg string) {
	t.Helper()
	e := decodeAs[struct{ Error string }](t, a, status)
	if !strings.Contains(e.Error, msg) {
		t.Errorf("error %q, want it to say %q", e.Error, msg)
	}
}

// rewriteRun sets columns of the row of the run id in the history of s, as
// set says in SQL: the history of v0.7 holds rows that the store no longer
// writes.
func rewriteRun(t *testing.T, s *Server, id, set string) {
	t.Helper()
	db, err := sqlite.Open(sqlite.Config{
		Path:        filepath.Join(s.cfg.Home, "stend.db"),
		BusyTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	n, err := dbx.NamedExecRowsAffected(t.Context(), db,
		"UPDATE runs SET "+set+" WHERE id = :id", map[string]any{"id": id})
	if err != nil || n != 1 {
		t.Fatalf("rewrite the run %s: %d rows, %v", id, n, err)
	}
}

// queuedRow are the columns of a run that v0.7 queued with stend rerun.
const queuedRow = `status = 'queued', trigger = 'rerun', pid = NULL,
alive_at = NULL, started_at = NULL, stand = 'stend-orders'`

// ids returns the ids of runs.
func ids(runs []runJSON) []string {
	var out []string
	for _, r := range runs {
		out = append(out, r.ID)
	}
	return out
}

// TestAPI_Projects: a project is added by its directory, named by its
// manifest or after the directory, listed by name and removed unless it
// has a run to go.
func TestAPI_Projects(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	type projects struct{ Projects []projectJSON }

	a := call(s, "GET", "/api/projects", "")
	if a.status != 200 || a.body != `{"projects":[]}` {
		t.Errorf("no projects: %d %s", a.status, a.body)
	}

	// a directory below a project with a manifest
	orders := newProject(t, "orders")
	below := filepath.Join(orders, "e2e", "tests")
	if err := os.MkdirAll(below, 0o755); err != nil {
		t.Fatal(err)
	}
	p := decodeAs[projectJSON](t, call(s, "POST", "/api/projects",
		`{"dir":"`+below+`"}`), 200)
	if p.Name != "orders" || p.Dir != orders || !p.Manifest ||
		p.AddedAt.IsZero() {
		t.Errorf("project of a manifest %+v", p)
	}

	// a directory without one: the history only
	legacy := filepath.Join(t.TempDir(), "legacy-api")
	if err := os.Mkdir(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	p = decodeAs[projectJSON](t, call(s, "POST", "/api/projects",
		`{"dir":"`+legacy+`/"}`), 200)
	if p.Name != "legacy-api" || p.Dir != legacy || p.Manifest {
		t.Errorf("project without a manifest %+v", p)
	}

	got := decodeAs[projects](t, call(s, "GET", "/api/projects", ""), 200)
	if len(got.Projects) != 2 || got.Projects[0].Name != "legacy-api" ||
		got.Projects[1].Name != "orders" {
		t.Errorf("projects %+v", got.Projects)
	}

	broken := t.TempDir()
	writeFile(t, filepath.Join(broken, ".stend", "stend.yaml"), "project: [")
	file := filepath.Join(legacy, "notes.txt")
	writeFile(t, file, "")
	refused := map[string]string{
		"":                              "dir: the directory",
		`{}`:                            "dir: the directory",
		`{"dir":"e2e/tests"}`:           "want an absolute path",
		`{"dir":"` + legacy + `/nope"}`: "no such file",
		`{"dir":"` + file + `"}`:        "is not a directory",
		`{"dir":"` + broken + `"}`:      "stend.yaml",
		`{"dir":5}`:                     "the body is not the JSON",
		`dir=/src`:                      "the body is not the JSON",
		`{"dir":"/"` + strings.Repeat(" ", maxBody) + `}`: "too large",
	}
	for body, msg := range refused {
		a := call(s, "POST", "/api/projects", body)
		if a.status != 400 || !strings.Contains(a.body, msg) {
			t.Errorf("POST %.40s: %d %.200s, want 400 with %q", body,
				a.status, a.body, msg)
		}
	}

	a = call(s, "DELETE", "/api/projects/legacy-api", "")
	if a.status != 204 || a.body != "" {
		t.Errorf("DELETE: %d %s", a.status, a.body)
	}
	got = decodeAs[projects](t, call(s, "GET", "/api/projects", ""), 200)
	if len(got.Projects) != 1 || got.Projects[0].Name != "orders" {
		t.Errorf("projects after DELETE %+v", got.Projects)
	}
	wantError(t, call(s, "DELETE", "/api/projects/legacy-api", ""), 404,
		"no project legacy-api")

	pr, err := s.store.EnsureProject(t.Context(), "orders", orders, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.CreateRun(t.Context(), history.NewRun{
		ProjectID: pr.ID, Dir: orders, Stand: "stend-orders",
		PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	wantError(t, call(s, "DELETE", "/api/projects/orders", ""), 409,
		"1 run running")
}

// TestAPI_Runs: the runs come newest first, filtered and limited, without
// their results; a run comes with them. A run whose process went away is
// interrupted before it is read.
func TestAPI_Runs(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	ctx := t.Context()
	orders, err := s.store.EnsureProject(ctx, "orders", "/src/orders", true)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := s.store.EnsureProject(ctx, "legacy", "/src/legacy", false)
	if err != nil {
		t.Fatal(err)
	}
	newRun := func(n history.NewRun) string {
		t.Helper()
		r, err := s.store.CreateRun(ctx, n)
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	passed := newRun(history.NewRun{ProjectID: orders.ID, Dir: "/src/orders",
		Stand: "stend-orders", Revision: "abc", Dirty: true,
		StendVersion: "v1", PID: os.Getpid()})
	for _, res := range []history.Result{
		{File: "tests/01.orders/01.list.hurl", OK: true, TimeMS: 12,
			AssertsOK: 3, Asserts: 3},
		{File: "tests/01.orders/02.create.hurl", Variant: "locale=de",
			OK: true, TimeMS: 30, AssertsOK: 2, Asserts: 2},
	} {
		if _, err := s.store.AddResult(ctx, passed, res); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.store.FinishRun(ctx, passed, history.Passed,
		""); err != nil {
		t.Fatal(err)
	}
	failed := newRun(history.NewRun{ProjectID: legacy.ID, Dir: "/src/legacy",
		PID: os.Getpid()})
	if _, err := s.store.FinishRun(ctx, failed, history.Aborted,
		"no suites found"); err != nil {
		t.Fatal(err)
	}
	running := newRun(history.NewRun{ProjectID: orders.ID,
		Dir: "/src/orders", Stand: "stend-orders", PID: os.Getpid()})

	type runs struct{ Runs []runJSON }
	tests := []struct {
		query string
		want  []string
	}{
		{"", []string{running, failed, passed}},
		{"?project=orders", []string{running, passed}},
		{"?status=aborted", []string{failed}},
		{"?project=orders&status=running", []string{running}},
		{"?limit=1", []string{running}},
		{"?limit=0", []string{running, failed, passed}},
		{"?project=nope", nil},
	}
	for _, tt := range tests {
		got := decodeAs[runs](t, call(s, "GET", "/api/runs"+tt.query, ""),
			200)
		if !slices.Equal(ids(got.Runs), tt.want) {
			t.Errorf("runs%s: %v, want %v", tt.query, ids(got.Runs), tt.want)
		}
		for _, r := range got.Runs {
			if r.Results != nil {
				t.Errorf("runs%s: run %s with results", tt.query, r.ID)
			}
		}
	}
	for query, msg := range map[string]string{
		"?status=done":   "status done: want running",
		"?status=queued": "status queued: want running",
		"?limit=-1":      "limit -1: want a number",
		"?limit=ten":     "limit ten: want a number",
	} {
		wantError(t, call(s, "GET", "/api/runs"+query, ""), 400, msg)
	}

	r := decodeAs[runJSON](t, call(s, "GET", "/api/runs/"+passed, ""), 200)
	if r.ID != passed || r.Project != "orders" || r.Stand != "stend-orders" ||
		r.Status != history.Passed || r.Trigger != history.TriggerCLI ||
		r.Revision != "abc" || !r.Dirty || r.StendVersion != "v1" ||
		r.Total != 0 || r.Passed != 2 || r.Failed != 0 ||
		r.PID != os.Getpid() || r.StartedAt.IsZero() ||
		r.FinishedAt.IsZero() || len(r.Results) != 2 {
		t.Errorf("passed run %+v", r)
	}
	want := resultJSON{Seq: 2, File: "tests/01.orders/02.create.hurl",
		TestID: "orders/create[locale=de]", Variant: "locale=de", OK: true,
		TimeMS: 30, AssertsOK: 2, Asserts: 2}
	if len(r.Results) == 2 && r.Results[1] != want {
		t.Errorf("result %+v, want %+v", r.Results[1], want)
	}

	// A running run: no times it has not reached, an empty list of results.
	a := call(s, "GET", "/api/runs/"+running, "")
	var fields map[string]any
	if err := json.Unmarshal([]byte(a.body), &fields); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"finished_at", "error", "rerun_of"} {
		if _, ok := fields[k]; ok {
			t.Errorf("running run with %s: %s", k, a.body)
		}
	}
	if !strings.Contains(a.body, `"results":[]`) {
		t.Errorf("running run %s", a.body)
	}
	if r := decodeAs[runJSON](t, call(s, "GET", "/api/runs/"+failed, ""),
		200); r.Error != "no suites found" || r.Stand != "" {
		t.Errorf("aborted run %+v", r)
	}
	wantError(t, call(s, "GET", "/api/runs/NOSUCHRUN", ""), 404,
		"no run NOSUCHRUN")

	// A run of a process that went away a while ago.
	old := time.Now().Add(-history.StaleAfter - time.Minute)
	st, err := history.Open(ctx, s.cfg.Home,
		history.WithClock(func() time.Time { return old }))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	stale, err := st.CreateRun(ctx, history.NewRun{ProjectID: legacy.ID,
		Dir: "/src/legacy", PID: 4242})
	if err != nil {
		t.Fatal(err)
	}
	r = decodeAs[runJSON](t, call(s, "GET", "/api/runs/"+stale.ID, ""), 200)
	if r.Status != history.Interrupted ||
		!strings.Contains(r.Error, "pid 4242") {
		t.Errorf("stale run %+v", r)
	}
}

// TestAPI_QueuedRun: a run that the queue of v0.7 left is not shown as
// waiting: the first look at the history interrupts it.
func TestAPI_QueuedRun(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	p, err := s.store.EnsureProject(t.Context(), "orders", "/src/orders",
		true)
	if err != nil {
		t.Fatal(err)
	}
	passed := finished(t, s, history.NewRun{ProjectID: p.ID,
		Dir: "/src/orders", Stand: "stend-orders"}, history.Passed)
	queued := finished(t, s, history.NewRun{ProjectID: p.ID,
		Dir: "/src/orders"}, history.Passed)
	rewriteRun(t, s, queued.ID, queuedRow+", finished_at = NULL, "+
		"rerun_of = '"+passed.ID+"'")

	r := decodeAs[runJSON](t, call(s, "GET", "/api/runs/"+queued.ID, ""),
		200)
	if r.Status != history.Interrupted || r.FinishedAt.IsZero() ||
		r.Error != "it never started: stend has no queue any more" ||
		r.Trigger != history.TriggerRerun || r.RerunOf != passed.ID {
		t.Errorf("the queued run %+v", r)
	}
}

// TestAPI_Envs: the environments of the history with the state of their
// stands, looked up through internal/stand.
func TestAPI_Envs(t *testing.T) {
	drv := &fakeDriver{
		services: map[string][]environ.Service{"stend-orders": upServices},
		errs: map[string]error{
			"stend-billing": &compose.ForeignError{ID: "stend-billing",
				Dir: "/elsewhere/billing"},
			"stend-search": errors.New("cannot connect to the Docker daemon"),
		},
	}
	s := newServer(t, Config{Driver: drv})
	ctx := t.Context()
	orders := newProject(t, "orders")
	renamed := newProject(t, "users")
	gone := filepath.Join(t.TempDir(), "gone")
	stands := []struct{ id, dir, name string }{
		{"stend-orders", orders, ""},
		{"stend-orders_b", orders, "b"},
		{"stend-billing", newProject(t, "billing"), ""},
		{"stend-search", newProject(t, "search"), ""},
		{"stend-accounts", renamed, ""},
		{"stend-legacy", gone, ""},
	}
	for _, st := range stands {
		p, err := s.store.EnsureProject(ctx, strings.TrimPrefix(
			strings.TrimSuffix(st.id, "_b"), "stend-"), st.dir, true)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.store.EnsureEnv(ctx, st.id, p.ID, st.dir,
			st.name); err != nil {
			t.Fatal(err)
		}
	}
	got := decodeAs[struct{ Envs []envJSON }](t,
		call(s, "GET", "/api/envs", ""), 200)
	want := map[string]struct{ state, msg string }{
		"stend-accounts": {stateError, "is now the project users, whose " +
			"stand is stend-users"},
		"stend-billing": {stateForeign, "belongs to /elsewhere/billing"},
		"stend-legacy":  {stateError, "no such file"},
		"stend-orders":  {stateUp, ""},
		"stend-orders_b": {stateDown, "the stand stend-orders_b is not " +
			"up: stend up --name b starts it"},
		"stend-search": {stateError, "cannot connect"},
	}
	var gotIDs []string
	for _, e := range got.Envs {
		gotIDs = append(gotIDs, e.ID)
		w := want[e.ID]
		if e.State != w.state || !strings.Contains(e.Message, w.msg) ||
			(w.msg == "") != (e.Message == "") {
			t.Errorf("%s: %s %q, want %s %q", e.ID, e.State, e.Message,
				w.state, w.msg)
		}
	}
	if !slices.IsSorted(gotIDs) || len(gotIDs) != len(want) {
		t.Errorf("envs %v, want all of them by id", gotIDs)
	}
	for _, e := range got.Envs {
		if e.ID == "stend-orders_b" && e.Name != "b" {
			t.Errorf("copy %+v", e)
		}
	}
}

// hangingDriver is a Docker that does not answer: a lookup waits until its
// context ends. It counts the lookups that wait at once.
type hangingDriver struct {
	environ.Driver
	mu        sync.Mutex
	now, most int
	calls     int
}

func (d *hangingDriver) Services(ctx context.Context,
	_ *environ.Env) ([]environ.Service, error) {
	d.mu.Lock()
	d.now++
	d.calls++
	d.most = max(d.most, d.now)
	d.mu.Unlock()
	<-ctx.Done()
	d.mu.Lock()
	d.now--
	d.mu.Unlock()
	return nil, ctx.Err()
}

// TestAPI_EnvsHangingDocker: a Docker that does not answer makes each
// state an error after stateTimeout, the list comes all the same, and no
// more than maxLookups lookups wait at once.
func TestAPI_EnvsHangingDocker(t *testing.T) {
	defer func(d time.Duration) { stateTimeout = d }(stateTimeout)
	stateTimeout = 50 * time.Millisecond
	drv := &hangingDriver{}
	s := newServer(t, Config{Driver: drv})
	ctx := t.Context()
	const n = 2*maxLookups + 1
	for i := range n {
		name := fmt.Sprintf("p%d", i)
		dir := newProject(t, name)
		p, err := s.store.EnsureProject(ctx, name, dir, true)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.store.EnsureEnv(ctx, "stend-"+name, p.ID, dir,
			""); err != nil {
			t.Fatal(err)
		}
	}

	began := time.Now()
	got := decodeAs[struct{ Envs []envJSON }](t,
		call(s, "GET", "/api/envs", ""), 200)
	took := time.Since(began)

	if len(got.Envs) != n {
		t.Fatalf("%d envs, want %d", len(got.Envs), n)
	}
	for _, e := range got.Envs {
		if e.State != stateError ||
			!strings.Contains(e.Message, "deadline exceeded") {
			t.Errorf("%s: %s %q, want an error of the timeout", e.ID,
				e.State, e.Message)
		}
	}
	rounds := time.Duration((n + maxLookups - 1) / maxLookups)
	if took < rounds*stateTimeout || took > 5*time.Second {
		t.Errorf("the list came after %s, want %d rounds of %s", took,
			rounds, stateTimeout)
	}
	if drv.calls != n || drv.most > maxLookups {
		t.Errorf("%d lookups, %d at once; want %d, at most %d", drv.calls,
			drv.most, n, maxLookups)
	}
}
