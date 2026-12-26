package history

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/skit/dbx"
)

// addRun records a run of the project projectID that is in status by now,
// through the store, and returns its id: a running run, or one that ended
// in status.
func addRun(t *testing.T, s *Store, projectID int64, status Status) string {
	t.Helper()
	ctx := t.Context()
	n := NewRun{ProjectID: projectID, Dir: "/src", PID: 4242,
		StendVersion: "dev"}
	r, err := s.CreateRun(ctx, n)
	if err != nil {
		t.Fatal(err)
	}
	if status.Final() {
		if ok, err := s.FinishRun(ctx, r.ID, status, ""); err != nil || !ok {
			t.Fatalf("FinishRun(%s): %t, %v", status, ok, err)
		}
	}
	return r.ID
}

// names returns the names of ps.
func names(ps []Project) string {
	var ns []string
	for _, p := range ps {
		ns = append(ns, p.Name)
	}
	return strings.Join(ns, ",")
}

// TestEnsureProject: a new project is added at the time of the clock; a
// known one keeps its id and time and takes the new directory and
// manifest, but a project with a manifest keeps them against a record
// without one: a directory of the same name, or STEND_MANIFEST=0.
func TestEnsureProject(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock()
	s := openTestStore(t, clock)

	p, err := s.EnsureProject(ctx, "orders", "/src/orders", true)
	if err != nil {
		t.Fatal(err)
	}
	want := Project{ID: p.ID, Name: "orders", Dir: "/src/orders",
		Manifest: true, AddedAt: clock.now()}
	if p != want || p.ID == 0 {
		t.Errorf("new project %+v, want %+v", p, want)
	}

	clock.move(time.Hour)
	p, err = s.EnsureProject(ctx, "orders", "/wt/orders", true)
	if err != nil {
		t.Fatal(err)
	}
	want.Dir = "/wt/orders"
	if p != want {
		t.Errorf("known project %+v, want %+v", p, want)
	}
	for _, dir := range []string{"/tmp/orders", "/wt/orders"} {
		p, err = s.EnsureProject(ctx, "orders", dir, false)
		if err != nil {
			t.Fatal(err)
		}
		if p != want {
			t.Errorf("%s without a manifest: %+v, want %+v", dir, p, want)
		}
	}

	if _, err := s.EnsureProject(ctx, "notes", "/a/notes", false); err != nil {
		t.Fatal(err)
	}
	p, err = s.EnsureProject(ctx, "notes", "/b/notes", false)
	if err != nil || p.Dir != "/b/notes" || p.Manifest {
		t.Errorf("a project without a manifest: %+v, %v; want /b/notes", p,
			err)
	}
	p, err = s.EnsureProject(ctx, "notes", "/a/notes", true)
	if err != nil || p.Dir != "/a/notes" || !p.Manifest {
		t.Errorf("a project that got a manifest: %+v, %v; want /a/notes "+
			"with it", p, err)
	}

	for _, args := range [][2]string{{"", "/src"}, {"x", ""}} {
		_, err := s.EnsureProject(ctx, args[0], args[1], true)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("EnsureProject(%q, %q): %v", args[0], args[1], err)
		}
	}
}

// TestProjects: the projects come by name, without the removed ones; a
// removed project comes back with its next run, with the same id.
func TestProjects(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock()
	s := openTestStore(t, clock)

	ps, err := s.Projects(ctx)
	if err != nil || len(ps) != 0 {
		t.Fatalf("projects of a new home: %+v, %v", ps, err)
	}
	var orders Project
	for _, name := range []string{"payments", "orders", "users"} {
		p, err := s.EnsureProject(ctx, name, "/src/"+name, true)
		if err != nil {
			t.Fatal(err)
		}
		if name == "orders" {
			orders = p
		}
	}
	addRun(t, s, orders.ID, Passed)

	if err := s.RemoveProject(ctx, "orders"); err != nil {
		t.Fatal(err)
	}
	ps, err = s.Projects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(ps); got != "payments,users" {
		t.Errorf("projects after rm: %s", got)
	}

	p, err := s.EnsureProject(ctx, "orders", "/src/orders", true)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != orders.ID || !p.RemovedAt.IsZero() {
		t.Errorf("project back after a run: %+v, was %+v", p, orders)
	}
	ps, err = s.Projects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(ps); got != "orders,payments,users" {
		t.Errorf("projects after a run: %s", got)
	}
	n, err := dbx.QueryOne[int](ctx, s.db, "SELECT count(*) FROM runs")
	if err != nil || n != 1 {
		t.Errorf("runs after rm and back: %d, %v", n, err)
	}
}

// TestRemoveProject: an unknown or removed project is not found; one with
// a running run is refused until its runs end.
func TestRemoveProject(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock()
	s := openTestStore(t, clock)

	if err := s.RemoveProject(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("rm of an unknown project: %v", err)
	}
	p, err := s.EnsureProject(ctx, "orders", "/src/orders", true)
	if err != nil {
		t.Fatal(err)
	}
	addRun(t, s, p.ID, Running)
	addRun(t, s, p.ID, Failed)

	err = s.RemoveProject(ctx, "orders")
	const want = "project orders has 1 run running: wait for them to end, " +
		"or stop them"
	if !errors.Is(err, ErrConflict) || err.Error() != want {
		t.Errorf("rm with a live run: %v, want %s", err, want)
	}
	clock.move(StaleAfter + time.Millisecond)
	if n, err := s.InterruptStale(ctx); err != nil || n != 1 {
		t.Fatalf("InterruptStale: %d, %v", n, err)
	}
	if err := s.RemoveProject(ctx, "orders"); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveProject(ctx, "orders"); !errors.Is(err, ErrNotFound) {
		t.Errorf("rm of a removed project: %v", err)
	}
}

// TestEnsureEnv: an environment is added, then updated with its project,
// directory and name.
func TestEnsureEnv(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock()
	s := openTestStore(t, clock)
	orders, err := s.EnsureProject(ctx, "orders", "/src/orders", true)
	if err != nil {
		t.Fatal(err)
	}

	es, err := s.Envs(ctx)
	if err != nil || len(es) != 0 {
		t.Fatalf("environments of a new home: %+v, %v", es, err)
	}
	err = s.EnsureEnv(ctx, "stend-orders_b", orders.ID, "/src/orders", "b")
	if err != nil {
		t.Fatal(err)
	}
	err = s.EnsureEnv(ctx, "stend-orders", orders.ID, "/src/orders", "")
	if err != nil {
		t.Fatal(err)
	}

	clock.move(time.Minute)
	err = s.EnsureEnv(ctx, "stend-orders", orders.ID, "/wt/orders", "")
	if err != nil {
		t.Fatal(err)
	}
	es, err = s.Envs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []Env{
		{ID: "stend-orders", ProjectID: orders.ID, Dir: "/wt/orders",
			UpdatedAt: clock.now()},
		{ID: "stend-orders_b", ProjectID: orders.ID, Dir: "/src/orders",
			Name: "b", UpdatedAt: clock.now().Add(-time.Minute)},
	}
	if len(es) != len(want) {
		t.Fatalf("environments %+v, want %+v", es, want)
	}
	for i := range want {
		if es[i] != want[i] {
			t.Errorf("environment %d: %+v, want %+v", i, es[i], want[i])
		}
	}

	// The same environment again is no write: updated_at stays.
	clock.move(time.Minute)
	err = s.EnsureEnv(ctx, "stend-orders", orders.ID, "/wt/orders", "")
	if err != nil {
		t.Fatal(err)
	}
	es, err = s.Envs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !es[0].UpdatedAt.Equal(want[0].UpdatedAt) {
		t.Errorf("updated_at moved to %s with nothing changed",
			es[0].UpdatedAt)
	}

	if err := s.EnsureEnv(ctx, "", orders.ID, "/src", ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("EnsureEnv without an id: %v", err)
	}
	if err := s.EnsureEnv(ctx, "stend-x", orders.ID+100, "/src", ""); err == nil {
		t.Error("EnsureEnv of an unknown project")
	}
}

// TestEnv: an environment by its id; an unknown one is not found.
func TestEnv(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	e, err := f.s.Env(ctx, standB)
	if err != nil || e.ID != standB || e.Name != "b" ||
		e.Dir != "/src/orders" {
		t.Errorf("Env(%s): %+v, %v", standB, e, err)
	}
	_, err = f.s.Env(ctx, "stend-nope")
	if !errors.Is(err, ErrNotFound) ||
		err.Error() != "no environment stend-nope" {
		t.Errorf("Env of an unknown one: %v", err)
	}
}
