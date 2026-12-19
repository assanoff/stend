package history

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/skit/dbx"

	"github.com/assanoff/stend/internal/hurl"
)

// addRun records a run of the project projectID that is in status by now,
// through the store, and returns its id: a queued run on a stand of its
// own, a running run of the CLI, or a run of the CLI that ended in status.
func addRun(t *testing.T, s *Store, projectID int64, status Status) string {
	t.Helper()
	ctx := t.Context()
	n := NewRun{ProjectID: projectID, Dir: "/src", Trigger: TriggerCLI,
		PID: 4242, StendVersion: "dev"}
	if status == Queued {
		n.Trigger, n.PID, n.Stand = TriggerRerun, 0, "stend-q-"+hurl.NewRunID()
	}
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
// a queued or running run is refused until its runs end.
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
	queued := addRun(t, s, p.ID, Queued)
	addRun(t, s, p.ID, Running)
	addRun(t, s, p.ID, Failed)

	err = s.RemoveProject(ctx, "orders")
	if !errors.Is(err, ErrConflict) ||
		!strings.Contains(err.Error(), "2 runs queued or running") {
		t.Errorf("rm with 2 live runs: %v", err)
	}
	if _, err := s.RequestCancel(ctx, queued); err != nil {
		t.Fatal(err)
	}
	err = s.RemoveProject(ctx, "orders")
	if !errors.Is(err, ErrConflict) ||
		!strings.Contains(err.Error(), "1 run queued or running") {
		t.Errorf("rm with 1 live run: %v", err)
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
// directory and name; its hold stays.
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
	until := clock.now().Add(time.Hour)
	if err := s.Hold(ctx, "stend-orders", until, ByUser); err != nil {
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
			Hold:      Hold{Until: until, By: ByUser},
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

// TestHold: a hold holds until it ends; a person's hold replaces a run's,
// a run's does not replace a person's that has not ended; Release ends
// the hold of its holder only, or any with no holder given.
func TestHold(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock()
	s := openTestStore(t, clock)
	orders, err := s.EnsureProject(ctx, "orders", "/src/orders", true)
	if err != nil {
		t.Fatal(err)
	}
	const env = "stend-orders"
	if err := s.EnsureEnv(ctx, env, orders.ID, "/src/orders", ""); err != nil {
		t.Fatal(err)
	}
	held := func(want Hold, wantHeld bool) {
		t.Helper()
		h, ok, err := s.Held(ctx, env, clock.now())
		if err != nil {
			t.Fatal(err)
		}
		if h != want || ok != wantHeld {
			t.Errorf("Held = %+v, %t, want %+v, %t", h, ok, want, wantHeld)
		}
	}
	held(Hold{}, false)

	// A failed run holds it for 30 minutes.
	runHold := Hold{Until: clock.now().Add(30 * time.Minute), By: "RUN1"}
	if err := s.Hold(ctx, env, runHold.Until, runHold.By); err != nil {
		t.Fatal(err)
	}
	held(runHold, true)
	clock.move(29 * time.Minute)
	held(runHold, true)
	clock.move(time.Minute)
	held(Hold{}, false)

	// Another run's hold is not released by RUN1.
	runHold = Hold{Until: clock.now().Add(30 * time.Minute), By: "RUN2"}
	if err := s.Hold(ctx, env, runHold.Until, runHold.By); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Release(ctx, env, "RUN1"); err != nil || ok {
		t.Errorf("Release by RUN1 of RUN2's hold: %t, %v", ok, err)
	}
	held(runHold, true)

	// A person's hold replaces it, and a run's hold does not replace the
	// person's until it ends.
	userHold := Hold{Until: clock.now().Add(2 * time.Hour), By: ByUser}
	if err := s.Hold(ctx, env, userHold.Until, ByUser); err != nil {
		t.Fatal(err)
	}
	held(userHold, true)
	err = s.Hold(ctx, env, clock.now().Add(30*time.Minute), "RUN3")
	if err != nil {
		t.Fatal(err)
	}
	held(userHold, true)
	if ok, err := s.Release(ctx, env, "RUN2"); err != nil || ok {
		t.Errorf("Release by RUN2 of a person's hold: %t, %v", ok, err)
	}
	held(userHold, true)
	clock.move(2 * time.Hour)
	runHold = Hold{Until: clock.now().Add(30 * time.Minute), By: "RUN4"}
	if err := s.Hold(ctx, env, runHold.Until, runHold.By); err != nil {
		t.Fatal(err)
	}
	held(runHold, true)

	// Release by its run, then by anyone.
	if ok, err := s.Release(ctx, env, "RUN4"); err != nil || !ok {
		t.Errorf("Release by RUN4 of its hold: %t, %v", ok, err)
	}
	held(Hold{}, false)
	if ok, err := s.Release(ctx, env, ""); err != nil || ok {
		t.Errorf("Release of no hold: %t, %v", ok, err)
	}
	if err := s.Hold(ctx, env, clock.now().Add(time.Hour), ByUser); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Release(ctx, env, ""); err != nil || !ok {
		t.Errorf("Release by anyone: %t, %v", ok, err)
	}
	held(Hold{}, false)
	es, err := s.Envs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if es[0].Hold != (Hold{}) || !es[0].UpdatedAt.Equal(clock.now()) {
		t.Errorf("environment after release: %+v", es[0])
	}
}

// TestHold_Errors: an unknown environment is not found, and is not held;
// a hold needs a holder and an end to come.
func TestHold_Errors(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock()
	s := openTestStore(t, clock)
	orders, err := s.EnsureProject(ctx, "orders", "/src/orders", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureEnv(ctx, "stend-orders", orders.ID, "/src", ""); err != nil {
		t.Fatal(err)
	}
	later := clock.now().Add(time.Hour)

	err = s.Hold(ctx, "stend-nope", later, ByUser)
	if !errors.Is(err, ErrNotFound) || err.Error() != "no environment stend-nope" {
		t.Errorf("Hold of an unknown environment: %v", err)
	}
	if _, err := s.Release(ctx, "stend-nope", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("Release of an unknown environment: %v", err)
	}
	if _, ok, err := s.Held(ctx, "stend-nope", clock.now()); ok || err != nil {
		t.Errorf("Held of an unknown environment: %t, %v", ok, err)
	}
	for _, tt := range []struct {
		until time.Time
		by    string
	}{
		{later, ""},
		{clock.now(), ByUser},
		{clock.now().Add(-time.Second), ByUser},
	} {
		err := s.Hold(ctx, "stend-orders", tt.until, tt.by)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("Hold until %s by %q: %v", tt.until, tt.by, err)
		}
	}
}

// TestEnv: an environment by its id, the holds of all, and who holds one.
func TestEnv(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	until := f.clock.now().Add(time.Hour)
	if err := f.s.Hold(ctx, standB, until, ByUser); err != nil {
		t.Fatal(err)
	}
	e, err := f.s.Env(ctx, standB)
	if err != nil || e.ID != standB || e.Name != "b" ||
		e.Dir != "/src/orders" || !e.Hold.Until.Equal(until) {
		t.Errorf("Env(%s): %+v, %v", standB, e, err)
	}
	_, err = f.s.Env(ctx, "stend-nope")
	if !errors.Is(err, ErrNotFound) ||
		err.Error() != "no environment stend-nope" {
		t.Errorf("Env of an unknown one: %v", err)
	}
	holds, err := f.s.Holds(ctx)
	if err != nil || len(holds) != 2 || !holds[standA].Until.IsZero() ||
		!holds[standB].Until.Equal(until) {
		t.Errorf("Holds: %+v, %v", holds, err)
	}
	for by, want := range map[string]string{ByUser: "a person",
		"ABCDEFGHIJKLMNOP": "the failed run ABCDEFGHIJKLMNOP"} {
		if got := (Hold{By: by}).Holder(); got != want {
			t.Errorf("Holder of %s = %q, want %q", by, got, want)
		}
	}
}
