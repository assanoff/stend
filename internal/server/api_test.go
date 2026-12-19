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
	return serve(s.Handler(), req)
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
		Trigger: history.TriggerRerun}); err != nil {
		t.Fatal(err)
	}
	wantError(t, call(s, "DELETE", "/api/projects/orders", ""), 409,
		"1 run queued or running")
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
		Stand: "stend-orders", Trigger: history.TriggerCLI, Revision: "abc",
		Dirty: true, StendVersion: "v1", PID: os.Getpid()})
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
		Trigger: history.TriggerCLI, PID: os.Getpid()})
	if _, err := s.store.FinishRun(ctx, failed, history.Aborted,
		"no suites found"); err != nil {
		t.Fatal(err)
	}
	queued := newRun(history.NewRun{ProjectID: orders.ID, Dir: "/src/orders",
		Stand: "stend-orders", Trigger: history.TriggerRerun,
		RerunOf: passed})

	type runs struct{ Runs []runJSON }
	tests := []struct {
		query string
		want  []string
	}{
		{"", []string{queued, failed, passed}},
		{"?project=orders", []string{queued, passed}},
		{"?status=aborted", []string{failed}},
		{"?project=orders&status=queued", []string{queued}},
		{"?limit=1", []string{queued}},
		{"?limit=0", []string{queued, failed, passed}},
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
		"?status=done": "status done: want queued",
		"?limit=-1":    "limit -1: want a number",
		"?limit=ten":   "limit ten: want a number",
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

	// A queued run: no times it has not reached, an empty list of results.
	a := call(s, "GET", "/api/runs/"+queued, "")
	var fields map[string]any
	if err := json.Unmarshal([]byte(a.body), &fields); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"started_at", "finished_at", "pid", "error"} {
		if _, ok := fields[k]; ok {
			t.Errorf("queued run with %s: %s", k, a.body)
		}
	}
	if fields["rerun_of"] != passed ||
		!strings.Contains(a.body, `"results":[]`) {
		t.Errorf("queued run %s", a.body)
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
	defer st.Close()
	stale, err := st.CreateRun(ctx, history.NewRun{ProjectID: legacy.ID,
		Dir: "/src/legacy", Trigger: history.TriggerCLI, PID: 4242})
	if err != nil {
		t.Fatal(err)
	}
	r = decodeAs[runJSON](t, call(s, "GET", "/api/runs/"+stale.ID, ""), 200)
	if r.Status != history.Interrupted ||
		!strings.Contains(r.Error, "pid 4242") {
		t.Errorf("stale run %+v", r)
	}
}

// TestAPI_RerunCancel: a rerun queues a run of the agent on the same stand,
// releasing the hold of a failed run; cancel ends a queued run, asks the
// agent to stop its own and refuses a run in a terminal.
func TestAPI_RerunCancel(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	ctx := t.Context()
	orders, err := s.store.EnsureProject(ctx, "orders", "/src/orders", true)
	if err != nil {
		t.Fatal(err)
	}
	for id, name := range map[string]string{"stend-orders": "",
		"stend-orders_b": "b"} {
		err := s.store.EnsureEnv(ctx, id, orders.ID, "/src/orders", name)
		if err != nil {
			t.Fatal(err)
		}
	}
	newRun := func(stand, name string, pid int) history.Run {
		t.Helper()
		n := history.NewRun{ProjectID: orders.ID, Dir: "/src/orders",
			Stand: stand, Name: name, Trigger: history.TriggerRerun}
		if pid != 0 {
			n.Trigger, n.PID = history.TriggerCLI, pid
		}
		r, err := s.store.CreateRun(ctx, n)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	cli := newRun("stend-orders_b", "b", os.Getpid())
	if _, err := s.store.FinishRun(ctx, cli.ID, history.Failed,
		""); err != nil {
		t.Fatal(err)
	}
	err = s.store.Hold(ctx, "stend-orders_b", time.Now().Add(time.Hour),
		cli.ID)
	if err != nil {
		t.Fatal(err)
	}

	// another site cannot queue a run
	req := httptest.NewRequest("POST",
		"http://localhost:7070/api/runs/"+cli.ID+"/rerun", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	if a := serve(s.Handler(), req); a.status != 403 {
		t.Errorf("cross-site rerun: %d %s", a.status, a.body)
	}

	r := decodeAs[runJSON](t, call(s, "POST", "/api/runs/"+cli.ID+"/rerun",
		""), 201)
	if r.ID == cli.ID || r.Status != history.Queued ||
		r.Trigger != history.TriggerUI || r.RerunOf != cli.ID ||
		r.Project != "orders" || r.Dir != "/src/orders" ||
		r.Stand != "stend-orders_b" || r.Name != "b" {
		t.Errorf("rerun %+v", r)
	}
	if h, ok, err := s.store.Held(ctx, "stend-orders_b",
		time.Now()); err != nil || ok {
		t.Errorf("the hold of the failed run stays: %+v, %v", h, err)
	}
	all, err := s.store.Runs(ctx, history.RunFilter{})
	if err != nil || len(all) != 2 {
		t.Errorf("runs after a refused and a queued rerun: %d, %v",
			len(all), err)
	}

	legacy, err := s.store.EnsureProject(ctx, "legacy", "/src/legacy", false)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := s.store.CreateRun(ctx, history.NewRun{
		ProjectID: legacy.ID, Dir: "/src/legacy",
		Trigger: history.TriggerCLI, PID: os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, call(s, "POST", "/api/runs/"+plain.ID+"/rerun", ""), 400,
		"without .stend/stend.yaml")
	wantError(t, call(s, "POST", "/api/runs/NOSUCHRUN/rerun", ""), 404,
		"no run NOSUCHRUN")

	// cancel: the queued rerun ends at once
	c := decodeAs[runJSON](t, call(s, "POST", "/api/runs/"+r.ID+"/cancel",
		""), 200)
	if c.Status != history.Canceled || c.FinishedAt.IsZero() {
		t.Errorf("canceled queued run %+v", c)
	}
	wantError(t, call(s, "POST", "/api/runs/"+r.ID+"/cancel", ""), 409,
		"has ended: canceled")
	// a run in a terminal is stopped there
	wantError(t, call(s, "POST", "/api/runs/"+plain.ID+"/cancel", ""), 409,
		"Ctrl-C")
	// the agent's run: the agent is asked
	agent := newRun("stend-orders", "", 0)
	if got, ok, err := s.store.Claim(ctx, 777); err != nil || !ok ||
		got.ID != agent.ID {
		t.Fatalf("Claim: %+v, %t, %v", got, ok, err)
	}
	c = decodeAs[runJSON](t, call(s, "POST",
		"/api/runs/"+agent.ID+"/cancel", ""), 200)
	if c.Status != history.Running || !c.CancelRequested {
		t.Errorf("agent run after cancel %+v", c)
	}
	wantError(t, call(s, "POST", "/api/runs/NOSUCHRUN/cancel", ""), 404,
		"no run NOSUCHRUN")
}

// TestAPI_Envs: the environments of the history with the state of their
// stands, looked up through internal/stand, and their holds that hold now.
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
	until := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	err := s.store.Hold(ctx, "stend-orders", until, history.ByUser)
	if err != nil {
		t.Fatal(err)
	}
	// a hold that has ended
	past := time.Now().Add(-time.Hour)
	st, err := history.Open(ctx, s.cfg.Home,
		history.WithClock(func() time.Time { return past }))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	err = st.Hold(ctx, "stend-orders_b", past.Add(time.Minute), "RUNID")
	if err != nil {
		t.Fatal(err)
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
		switch {
		case e.ID == "stend-orders":
			if e.Hold == nil || !e.Hold.Until.Equal(until) ||
				e.Hold.By != history.ByUser || e.Dir != orders {
				t.Errorf("held env %+v, hold %+v", e, e.Hold)
			}
		case e.Hold != nil:
			t.Errorf("%s held: %+v", e.ID, e.Hold)
		}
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

// TestAPI_Hold: a person holds an environment for 30 minutes or for
// "for", and releases it, whoever holds it.
func TestAPI_Hold(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	ctx := t.Context()
	dir := newProject(t, "orders")
	p, err := s.store.EnsureProject(ctx, "orders", dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.EnsureEnv(ctx, "stend-orders", p.ID, dir,
		""); err != nil {
		t.Fatal(err)
	}

	for body, d := range map[string]time.Duration{
		"":              30 * time.Minute,
		`{}`:            30 * time.Minute,
		`{"for":"2h"}`:  2 * time.Hour,
		`{"for":"90s"}`: 90 * time.Second,
	} {
		before := time.Now()
		e := decodeAs[envJSON](t, call(s, "POST",
			"/api/envs/stend-orders/hold", body), 200)
		after := time.Now()
		if e.ID != "stend-orders" || e.State != stateDown || e.Hold == nil ||
			e.Hold.By != history.ByUser ||
			e.Hold.Until.Before(before.Add(d).Truncate(time.Millisecond)) ||
			e.Hold.Until.After(after.Add(d)) {
			t.Errorf("hold %q: %+v, hold %+v, want for %s", body, e, e.Hold, d)
		}
	}
	before, ok, err := s.store.Held(ctx, "stend-orders", time.Now())
	if err != nil || !ok {
		t.Fatalf("the hold before the refusals: %+v, %t, %v", before, ok, err)
	}
	for body, msg := range map[string]string{
		`{"for":"soon"}`: "for soon: want how long to hold the environment, " +
			"as 30m or 2h",
		`{"for":"-5m"}`: "for -5m: want how long",
		`{"for":"0s"}`:  "for 0s: want how long",
		`{"for":30}`:    "the body is not the JSON the request takes",
	} {
		wantError(t, call(s, "POST", "/api/envs/stend-orders/hold", body),
			400, msg)
		h, ok, err := s.store.Held(ctx, "stend-orders", time.Now())
		if err != nil || !ok || h != before {
			t.Errorf("hold after %s: %+v, %t, %v; want %+v", body, h, ok, err,
				before)
		}
	}
	wantError(t, call(s, "POST", "/api/envs/stend-nope/hold", ""), 404,
		"no environment stend-nope")

	release := func() {
		t.Helper()
		e := decodeAs[envJSON](t, call(s, "DELETE",
			"/api/envs/stend-orders/hold", ""), 200)
		if e.Hold != nil || e.ID != "stend-orders" {
			t.Errorf("released %+v, hold %+v", e, e.Hold)
		}
	}
	release()
	release() // not held: nothing to release
	if h, ok, err := s.store.Held(ctx, "stend-orders",
		time.Now()); err != nil || ok {
		t.Errorf("held after the release: %+v, %v", h, err)
	}

	// a failed run's hold is released too
	err = s.store.Hold(ctx, "stend-orders", time.Now().Add(time.Hour),
		"RUNID")
	if err != nil {
		t.Fatal(err)
	}
	if h, ok, err := s.store.Held(ctx, "stend-orders",
		time.Now()); err != nil || !ok || h.By != "RUNID" {
		t.Fatalf("the hold of a run: %+v, %t, %v", h, ok, err)
	}
	release()
	wantError(t, call(s, "DELETE", "/api/envs/stend-nope/hold", ""), 404,
		"no environment stend-nope")
}
