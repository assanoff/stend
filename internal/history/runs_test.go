package history

import (
	"errors"
	"maps"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/assanoff/skit/dbx"
)

// Stands and processes of the run tests.
const (
	standA = "stend-orders"   // the default stand of orders
	standB = "stend-orders_b" // its copy b
	cliPID = 4242             // a stend suite in a terminal
)

// runFixture is a store on a test clock with the project orders and its
// stands standA and standB.
type runFixture struct {
	t      *testing.T
	s      *Store
	clock  *testClock
	orders Project
}

// newRunFixture returns a new runFixture.
func newRunFixture(t *testing.T) *runFixture {
	t.Helper()
	clock := newTestClock()
	s := openTestStore(t, clock)
	orders, err := s.EnsureProject(t.Context(), "orders", "/src/orders", true)
	if err != nil {
		t.Fatal(err)
	}
	for id, name := range map[string]string{standA: "", standB: "b"} {
		err := s.EnsureEnv(t.Context(), id, orders.ID, "/src/orders", name)
		if err != nil {
			t.Fatal(err)
		}
	}
	return &runFixture{t: t, s: s, clock: clock, orders: orders}
}

// cli records a running run of stend suite by pid on stand.
func (f *runFixture) cli(stand string, pid int) Run {
	f.t.Helper()
	r, err := f.s.CreateRun(f.t.Context(), NewRun{ProjectID: f.orders.ID,
		Dir: "/src/orders", Stand: stand, PID: pid})
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// run returns the run id with its results.
func (f *runFixture) run(id string) Run {
	f.t.Helper()
	r, err := f.s.Run(f.t.Context(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// finish ends the running run id with status, which it must do.
func (f *runFixture) finish(id string, status Status, msg string) {
	f.t.Helper()
	ok, err := f.s.FinishRun(f.t.Context(), id, status, msg)
	if err != nil || !ok {
		f.t.Fatalf("FinishRun(%s, %s): %t, %v", id, status, ok, err)
	}
}

// wantStatus checks that the run id is in status with the error msg.
func (f *runFixture) wantStatus(id string, status Status, msg string) Run {
	f.t.Helper()
	r := f.run(id)
	if r.Status != status || r.Error != msg {
		f.t.Errorf("run %s: %s %q, want %s %q", id, r.Status, r.Error,
			status, msg)
	}
	return r
}

// TestCreateRun: a run is recorded running with what was given, the time of
// the clock and a new id.
func TestCreateRun(t *testing.T) {
	f := newRunFixture(t)
	t0 := f.clock.now()

	r, err := f.s.CreateRun(t.Context(), NewRun{ProjectID: f.orders.ID,
		Dir: "/src/orders", Stand: standB, Name: "b", Revision: "abc123",
		Dirty: true, StendVersion: "v1.2.3", PID: cliPID})
	if err != nil {
		t.Fatal(err)
	}
	want := Run{ID: r.ID, ProjectID: f.orders.ID, Project: "orders",
		Dir: "/src/orders", Stand: standB, Name: "b", Status: Running,
		Trigger: TriggerCLI, Revision: "abc123", Dirty: true,
		StendVersion: "v1.2.3", PID: cliPID, AliveAt: t0, CreatedAt: t0,
		StartedAt: t0, UpdatedAt: t0}
	if !reflect.DeepEqual(r, want) {
		t.Errorf("run\n%+v, want\n%+v", r, want)
	}
	if !regexp.MustCompile(`^[A-Z2-7]{16}$`).MatchString(r.ID) {
		t.Errorf("id %q is not of the format of a run id", r.ID)
	}
	if got := f.run(r.ID); !reflect.DeepEqual(got, r) {
		t.Errorf("Run of the run\n%+v, want\n%+v", got, r)
	}
	if other := f.cli("", cliPID); other.ID == r.ID {
		t.Errorf("two runs with the id %s", r.ID)
	}
}

// TestCreateRun_Invalid: a run that cannot be executed as given is refused,
// and nothing is recorded.
func TestCreateRun_Invalid(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	ok := NewRun{ProjectID: f.orders.ID, Dir: "/src/orders", Stand: standA,
		PID: cliPID}
	for _, tt := range []struct {
		name   string
		change func(*NewRun)
		kind   error
	}{
		{"no directory", func(n *NewRun) { n.Dir = "" }, ErrInvalid},
		{"no pid", func(n *NewRun) { n.PID = 0 }, ErrInvalid},
		{"negative pid", func(n *NewRun) { n.PID = -1 }, ErrInvalid},
		{"unknown project", func(n *NewRun) { n.ProjectID += 100 },
			ErrNotFound},
	} {
		n := ok
		tt.change(&n)
		if _, err := f.s.CreateRun(ctx, n); !errors.Is(err, tt.kind) {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.kind)
		}
	}
	runs, err := f.s.Runs(ctx, RunFilter{})
	if err != nil || len(runs) != 0 {
		t.Errorf("runs after refusals: %+v, %v", runs, err)
	}
}

// TestCreateRun_BusyStand: a running run on a stand with a running run is
// refused, naming that run; another stand and runs without a stand are
// not; a stand is free again once its run ends or loses its process.
func TestCreateRun_BusyStand(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	first := f.cli(standA, cliPID)

	n := NewRun{ProjectID: f.orders.ID, Dir: "/wt/orders", Stand: standA,
		PID: cliPID + 1}
	_, err := f.s.CreateRun(ctx, n)
	want := "stand stend-orders is busy: run " + first.ID +
		" is running on it (pid 4242)"
	if !errors.Is(err, ErrConflict) || err.Error() != want {
		t.Errorf("a second run on a busy stand: %v, want %q", err, want)
	}
	f.cli(standB, cliPID+2)
	f.cli("", cliPID+3)
	f.cli("", cliPID+4)

	f.finish(first.ID, Passed, "")
	second, err := f.s.CreateRun(ctx, n)
	if err != nil {
		t.Fatalf("a run on a stand whose run ended: %v", err)
	}

	// A run that lost its process is interrupted, and the stand is free.
	f.clock.move(StaleAfter + time.Millisecond)
	if _, err := f.s.CreateRun(ctx, n); err != nil {
		t.Fatalf("a run on a stand of a stale run: %v", err)
	}
	f.wantStatus(second.ID, Interrupted,
		"its process (pid 4243) gave no heartbeat for 60 s")
}

// TestRunStates: a run ends in every state, with the times and the error it
// ends with.
func TestRunStates(t *testing.T) {
	for _, tt := range []struct {
		status Status
		msg    string
	}{
		{Passed, ""},
		{Failed, ""},
		{Aborted, "no suites"},
	} {
		t.Run(string(tt.status), func(t *testing.T) {
			f := newRunFixture(t)
			id := f.cli(standA, cliPID).ID
			started := f.clock.now()
			f.clock.move(time.Minute / 2)
			f.finish(id, tt.status, tt.msg)
			r := f.wantStatus(id, tt.status, tt.msg)
			now := f.clock.now()
			if !r.StartedAt.Equal(started) || !r.FinishedAt.Equal(now) ||
				!r.UpdatedAt.Equal(now) {
				t.Errorf("times of the run: started %s, finished %s, "+
					"updated %s; want %s, %s, %s", r.StartedAt,
					r.FinishedAt, r.UpdatedAt, started, now, now)
			}
		})
	}
}

// TestHeartbeat: a beat keeps a run alive; a run whose heartbeat is older
// than StaleAfter is interrupted, ended at its last heartbeat.
func TestHeartbeat(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	r := f.cli(standA, cliPID)
	created := f.clock.now()

	f.clock.move(50 * time.Second)
	beat := f.clock.now()
	if ok, err := f.s.Beat(ctx, r.ID, cliPID); err != nil || !ok {
		t.Fatalf("Beat: %t, %v", ok, err)
	}
	if ok, err := f.s.Beat(ctx, r.ID, cliPID+1); err != nil || ok {
		t.Errorf("Beat by another process: %t, %v", ok, err)
	}
	got := f.run(r.ID)
	if !got.AliveAt.Equal(beat) || !got.UpdatedAt.Equal(created) {
		t.Errorf("after a beat: alive at %s, updated at %s; want %s, %s",
			got.AliveAt, got.UpdatedAt, beat, created)
	}

	// 50 s after its start, and exactly StaleAfter after the beat, it is
	// still alive; a millisecond later it is not.
	f.clock.move(StaleAfter)
	if n, err := f.s.InterruptStale(ctx); err != nil || n != 0 {
		t.Errorf("InterruptStale at %s: %d, %v", StaleAfter, n, err)
	}
	f.wantStatus(r.ID, Running, "")
	f.clock.move(time.Millisecond)
	if n, err := f.s.InterruptStale(ctx); err != nil || n != 1 {
		t.Errorf("InterruptStale after %s: %d, %v", StaleAfter, n, err)
	}
	got = f.wantStatus(r.ID, Interrupted,
		"its process (pid 4242) gave no heartbeat for 60 s")
	if !got.FinishedAt.Equal(beat) || !got.UpdatedAt.Equal(f.clock.now()) {
		t.Errorf("interrupted run: finished at %s, updated at %s; want "+
			"%s, %s", got.FinishedAt, got.UpdatedAt, beat, f.clock.now())
	}
	if ok, err := f.s.Beat(ctx, r.ID, cliPID); err != nil || ok {
		t.Errorf("Beat of an interrupted run: %t, %v", ok, err)
	}
}

// TestLateWrites: once a run has ended, interrupted or finished,
// the writes of its process change nothing.
func TestLateWrites(t *testing.T) {
	for _, tt := range []struct {
		name string
		end  func(f *runFixture) Run
	}{
		{"interrupted", func(f *runFixture) Run {
			r := f.cli(standA, cliPID)
			f.clock.move(StaleAfter + time.Millisecond)
			if _, err := f.s.InterruptStale(f.t.Context()); err != nil {
				f.t.Fatal(err)
			}
			return r
		}},
		{"passed", func(f *runFixture) Run {
			r := f.cli(standA, cliPID)
			f.finish(r.ID, Passed, "")
			return r
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newRunFixture(t)
			ctx := t.Context()
			r := tt.end(f)
			before := f.run(r.ID)
			f.clock.move(time.Second)
			res := Result{File: "tests/orders/create.hurl", OK: true}
			for name, write := range map[string]func() (bool, error){
				"AddResult": func() (bool, error) {
					return f.s.AddResult(ctx, r.ID, res)
				},
				"SetTotal": func() (bool, error) {
					return f.s.SetTotal(ctx, r.ID, 5)
				},
				"Beat": func() (bool, error) {
					return f.s.Beat(ctx, r.ID, r.PID)
				},
				"FinishRun": func() (bool, error) {
					return f.s.FinishRun(ctx, r.ID, Failed, "late")
				},
			} {
				if ok, err := write(); err != nil || ok {
					t.Errorf("%s of an ended run: %t, %v", name, ok, err)
				}
			}
			if after := f.run(r.ID); !reflect.DeepEqual(after, before) {
				t.Errorf("late writes changed the run\n%+v, was\n%+v",
					after, before)
			}
		})
	}
}

// TestAddResult: the results of a run come in order with their test ids,
// and count as passed and failed.
func TestAddResult(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	r := f.cli(standA, cliPID)

	if ok, err := f.s.SetTotal(ctx, r.ID, 3); err != nil || !ok {
		t.Fatalf("SetTotal: %t, %v", ok, err)
	}
	results := []Result{
		{File: "tests/01.orders/01.list.hurl", OK: true, TimeMS: 12,
			AssertsOK: 3, Asserts: 3},
		{File: "tests/01.orders/02.create.hurl",
			Variant: "locale=de, region=eu", TimeMS: 40, AssertsOK: 1,
			Asserts: 2},
		{File: "tests/01.orders/02.create.hurl",
			Variant: "locale=en, region=eu", OK: true, TimeMS: 35,
			AssertsOK: 2, Asserts: 2},
	}
	for _, res := range results {
		f.clock.move(time.Second)
		if ok, err := f.s.AddResult(ctx, r.ID, res); err != nil || !ok {
			t.Fatalf("AddResult(%+v): %t, %v", res, ok, err)
		}
	}
	got := f.run(r.ID)
	if got.Total != 3 || got.Passed != 2 || got.Failed != 1 ||
		!got.UpdatedAt.Equal(f.clock.now()) {
		t.Errorf("run after 3 results: total %d, passed %d, failed %d, "+
			"updated at %s", got.Total, got.Passed, got.Failed, got.UpdatedAt)
	}
	ids := []string{"orders/list", "orders/create[locale=de,region=eu]",
		"orders/create[locale=en,region=eu]"}
	if len(got.Results) != len(results) {
		t.Fatalf("results %+v", got.Results)
	}
	for i, want := range results {
		want.Seq, want.TestID = i+1, ids[i]
		if got.Results[i] != want {
			t.Errorf("result %d: %+v, want %+v", i, got.Results[i], want)
		}
	}

	if _, err := f.s.AddResult(ctx, r.ID, Result{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("AddResult without a file: %v", err)
	}
	if _, err := f.s.SetTotal(ctx, r.ID, -1); !errors.Is(err, ErrInvalid) {
		t.Errorf("SetTotal(-1): %v", err)
	}
	if ok, err := f.s.AddResult(ctx, "NOSUCHRUN", results[0]); err != nil || ok {
		t.Errorf("AddResult of an unknown run: %t, %v", ok, err)
	}
}

// TestFinishRun_Invalid: a run ends only in a final state.
func TestFinishRun_Invalid(t *testing.T) {
	f := newRunFixture(t)
	r := f.cli(standA, cliPID)
	for _, status := range []Status{"queued", Running, "", "done"} {
		_, err := f.s.FinishRun(t.Context(), r.ID, status, "")
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("FinishRun(%q): %v", status, err)
		}
	}
	f.wantStatus(r.ID, Running, "")
}

// TestInterruptStale: the runs without a heartbeat for StaleAfter are
// interrupted, those with one stay running; a sweep that finds nothing
// stale writes nothing.
func TestInterruptStale(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	live := f.cli(standA, cliPID).ID
	stale := f.cli(standB, cliPID+1).ID
	f.clock.move(time.Second)
	if n, err := f.s.InterruptStale(ctx); err != nil || n != 0 {
		t.Fatalf("InterruptStale of live runs: %d, %v", n, err)
	}
	if r := f.run(stale); !r.UpdatedAt.Equal(r.CreatedAt) {
		t.Errorf("a sweep of nothing wrote: updated at %v", r.UpdatedAt)
	}
	if ok, err := f.s.Beat(ctx, live, cliPID); err != nil || !ok {
		t.Fatalf("Beat: %t, %v", ok, err)
	}
	f.clock.move(StaleAfter)
	if n, err := f.s.InterruptStale(ctx); err != nil || n != 1 {
		t.Fatalf("InterruptStale: %d, %v", n, err)
	}
	f.wantStatus(live, Running, "")
	f.wantStatus(stale, Interrupted, "its process (pid 4243) gave no "+
		"heartbeat for 60 s")
}

// TestInterruptStale_Queue: what the queue of v0.7 left in the history does
// not look alive: a queued run is interrupted at once, a run of the agent,
// also one whose cancel was asked, once its heartbeat is stale; a run that
// was canceled stays so. None of them, nor a hold, keeps a stand busy.
func TestInterruptStale_Queue(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	old := func(set string) string {
		t.Helper()
		id := f.cli("", cliPID).ID
		err := dbx.NamedExec(ctx, f.s.db, `UPDATE runs SET stand = :stand,
trigger = 'rerun', rerun_of = 'PREVIOUSRUN23456', `+set+` WHERE id = :id`,
			map[string]any{"id": id, "stand": standA})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	const unstarted = `pid = NULL, alive_at = NULL, started_at = NULL, `
	queued := old(unstarted + `status = 'queued'`)
	canceled := old(unstarted + `status = 'canceled', cancel = 1,
finished_at = created_at`)
	running := old(`pid = 777, pgid = 5001, cancel = 1`)
	err := dbx.NamedExec(ctx, f.s.db, `UPDATE envs SET held_by = 'user',
held_until = :until WHERE id = :id`, map[string]any{"id": standA,
		"until": millis(f.clock.now().Add(24 * time.Hour))})
	if err != nil {
		t.Fatal(err)
	}

	f.clock.move(time.Second)
	if n, err := f.s.InterruptStale(ctx); err != nil || n != 1 {
		t.Fatalf("InterruptStale: %d, %v; want the queued run", n, err)
	}
	r := f.wantStatus(queued, Interrupted,
		"it never started: stend has no queue any more")
	if r.Trigger != TriggerRerun || r.RerunOf != "PREVIOUSRUN23456" ||
		!r.StartedAt.IsZero() || !r.FinishedAt.Equal(f.clock.now()) {
		t.Errorf("the queued run after the sweep: %+v", r)
	}
	f.wantStatus(canceled, Canceled, "")
	f.wantStatus(running, Running, "")

	f.clock.move(StaleAfter)
	f.cli(standA, cliPID) // which sweeps first
	f.wantStatus(running, Interrupted,
		"its process (pid 777) gave no heartbeat for 60 s")
}

// TestRuns: the runs come newest first, by project, by status and up to a
// limit; an unknown run is not found.
func TestRuns(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	users, err := f.s.EnsureProject(ctx, "users", "/src/users", false)
	if err != nil {
		t.Fatal(err)
	}
	failed := addRun(t, f.s, f.orders.ID, Failed)
	f.clock.move(time.Second)
	onA := f.cli(standA, cliPID).ID
	f.clock.move(time.Second)
	passed := addRun(t, f.s, users.ID, Passed)
	f.clock.move(time.Second)
	running := addRun(t, f.s, users.ID, Running)

	for _, tt := range []struct {
		filter RunFilter
		want   []string
	}{
		{RunFilter{}, []string{running, passed, onA, failed}},
		{RunFilter{Project: "orders"}, []string{onA, failed}},
		{RunFilter{Project: "users", Status: Passed}, []string{passed}},
		{RunFilter{Status: Failed}, []string{failed}},
		{RunFilter{Stand: standA}, []string{onA}},
		{RunFilter{Stand: standA, Status: Passed}, nil},
		{RunFilter{Stand: standB}, nil},
		{RunFilter{Limit: 2}, []string{running, passed}},
		{RunFilter{Project: "nope"}, nil},
	} {
		runs, err := f.s.Runs(ctx, tt.filter)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range runs {
			got = append(got, r.ID)
			if r.Results != nil {
				t.Errorf("Runs gave the results of %s", r.ID)
			}
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Runs(%+v) = %v, want %v", tt.filter, got, tt.want)
		}
	}
	runs, err := f.s.Runs(ctx, RunFilter{Limit: 1})
	if err != nil || len(runs) != 1 || runs[0].Project != "users" {
		t.Errorf("the newest run: %+v, %v", runs, err)
	}

	_, err = f.s.Run(ctx, "NOSUCHRUN")
	if !errors.Is(err, ErrNotFound) || err.Error() != "no run NOSUCHRUN" {
		t.Errorf("Run of an unknown run: %v", err)
	}
}

// TestLatestRuns: the newest run of each project, as Runs of the project
// returns it first; a project without runs has none, and of two runs of
// the same millisecond the later one is the newest.
func TestLatestRuns(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	users, err := f.s.EnsureProject(ctx, "users", "/src/users", false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.s.EnsureProject(ctx, "billing", "/src/billing", false)
	if err != nil {
		t.Fatal(err)
	}
	addRun(t, f.s, f.orders.ID, Failed)
	f.clock.move(time.Second)
	addRun(t, f.s, users.ID, Passed)
	f.cli(standA, cliPID)
	newest := f.cli(standB, cliPID).ID // the same millisecond, later
	f.clock.move(time.Second)
	running := addRun(t, f.s, users.ID, Running)

	latest, err := f.s.LatestRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]string{}
	for id, r := range latest {
		got[id] = r.ID
		if r.ProjectID != id || r.Project == "" || r.Results != nil {
			t.Errorf("the latest run of the project %d: %+v", id, r)
		}
	}
	want := map[int64]string{f.orders.ID: newest, users.ID: running}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("LatestRuns = %v, want %v", got, want)
	}
	for _, p := range []string{"orders", "users"} {
		runs, err := f.s.Runs(ctx, RunFilter{Project: p, Limit: 1})
		if err != nil || len(runs) != 1 ||
			latest[runs[0].ProjectID].ID != runs[0].ID {
			t.Errorf("the latest run of %s: %+v, %v, LatestRuns %v", p, runs,
				err, got)
		}
	}
}

// TestFileTimes: every file has its time, over its variants, in the newest
// run of the project that passed or failed and has the file; runs that did
// not reach their end, and those of other projects, do not count.
func TestFileTimes(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	users, err := f.s.EnsureProject(ctx, "users", "/src/users", false)
	if err != nil {
		t.Fatal(err)
	}
	add := func(project int64, status Status, results ...Result) {
		t.Helper()
		run, err := f.s.CreateRun(ctx, NewRun{ProjectID: project,
			Dir: "/src", PID: cliPID})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range results {
			if _, err := f.s.AddResult(ctx, run.ID, r); err != nil {
				t.Fatal(err)
			}
		}
		f.finish(run.ID, status, "")
	}
	check := func(want map[string]int) {
		t.Helper()
		got, err := f.s.FileTimes(ctx, f.orders.ID)
		if err != nil || !maps.Equal(got, want) {
			t.Errorf("FileTimes = %v, %v, want %v", got, err, want)
		}
	}
	add(users.ID, Passed, Result{File: "a", TimeMS: 1})
	add(f.orders.ID, Aborted, Result{File: "a", TimeMS: 2})
	check(nil)
	add(f.orders.ID, Passed, Result{File: "a", TimeMS: 3},
		Result{File: "b", Variant: "x=1", TimeMS: 4},
		Result{File: "b", Variant: "x=2", TimeMS: 5})
	// a part of the suites, in the same millisecond, later
	add(f.orders.ID, Failed, Result{File: "a", TimeMS: 7})
	f.clock.move(time.Second)
	add(f.orders.ID, Canceled, Result{File: "a", TimeMS: 8})
	add(f.orders.ID, Interrupted, Result{File: "b", TimeMS: 9})
	check(map[string]int{"a": 7, "b": 9})
	for range timedRuns - 1 { // the full run is now too old, the part is not
		add(f.orders.ID, Passed)
	}
	check(map[string]int{"a": 7})
}

// TestChanged: Changed returns what was written since its cursor, runs and
// environments apart, and the rows of the cursor's millisecond again; a
// heartbeat is no change.
func TestChanged(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	changed := func(since Cursor) (Changes, []string, []string) {
		t.Helper()
		ch, err := f.s.Changed(ctx, since)
		if err != nil {
			t.Fatal(err)
		}
		var runs, envs []string
		for _, r := range ch.Runs {
			runs = append(runs, r.ID)
		}
		for _, e := range ch.Envs {
			envs = append(envs, e.ID)
		}
		return ch, runs, envs
	}

	t0 := f.clock.now()
	a := f.cli(standA, cliPID).ID
	f.clock.move(time.Second)
	b := f.cli(standB, cliPID).ID
	ch, runs, envs := changed(Cursor{})
	if !reflect.DeepEqual(runs, []string{a, b}) ||
		!reflect.DeepEqual(envs, []string{standA, standB}) {
		t.Errorf("changes from the start: runs %v, envs %v", runs, envs)
	}
	want := Cursor{Runs: f.clock.now(), Envs: t0}
	if ch.Next != want {
		t.Errorf("Next = %+v, want %+v", ch.Next, want)
	}

	// Nothing new: the rows of the cursor's millisecond again.
	_, runs, envs = changed(ch.Next)
	if !reflect.DeepEqual(runs, []string{b}) ||
		!reflect.DeepEqual(envs, []string{standA, standB}) {
		t.Errorf("changes with nothing new: runs %v, envs %v", runs, envs)
	}

	f.clock.move(time.Second)
	if ok, err := f.s.Beat(ctx, a, cliPID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	next := Cursor{Runs: ch.Next.Runs.Add(time.Millisecond),
		Envs: ch.Next.Envs.Add(time.Millisecond)}
	ch, runs, envs = changed(next)
	if runs != nil || envs != nil || ch.Next != next {
		t.Errorf("changes after a beat: runs %v, envs %v, next %+v", runs,
			envs, ch.Next)
	}

	f.clock.move(time.Second)
	if _, err := f.s.AddResult(ctx, a, Result{File: "tests/x.hurl"}); err != nil {
		t.Fatal(err)
	}
	err := f.s.EnsureEnv(ctx, standB, f.orders.ID, "/wt/orders", "b")
	if err != nil {
		t.Fatal(err)
	}
	ch, runs, envs = changed(next)
	if !reflect.DeepEqual(runs, []string{a}) ||
		!reflect.DeepEqual(envs, []string{standB}) {
		t.Errorf("changes after a result and a new directory: runs %v, envs %v",
			runs, envs)
	}
	if ch.Runs[0].Failed != 1 || ch.Envs[0].Dir != "/wt/orders" {
		t.Errorf("changed rows %+v, %+v", ch.Runs[0], ch.Envs[0])
	}
}

// TestLatest: the cursor of the latest writes, from which Changed returns
// only the rows of its milliseconds, then what is written after.
func TestLatest(t *testing.T) {
	clock := newTestClock()
	s := openTestStore(t, clock)
	ctx := t.Context()
	cur, err := s.Latest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if epoch := time.UnixMilli(0).UTC(); cur != (Cursor{epoch, epoch}) {
		t.Errorf("Latest of an empty history = %+v", cur)
	}

	f := &runFixture{t: t, s: s, clock: clock}
	f.orders, err = s.EnsureProject(ctx, "orders", "/src/orders", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureEnv(ctx, standA, f.orders.ID, "/src/orders",
		""); err != nil {
		t.Fatal(err)
	}
	envAt := clock.now()
	clock.move(time.Second)
	f.cli(standA, cliPID)
	clock.move(time.Second)
	b := f.cli(standB, cliPID)
	cur, err = s.Latest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Cursor{Runs: clock.now(), Envs: envAt}); cur != want {
		t.Errorf("Latest = %+v, want %+v", cur, want)
	}
	ch, err := s.Changed(ctx, cur)
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Runs) != 1 || ch.Runs[0].ID != b.ID || len(ch.Envs) != 1 {
		t.Errorf("Changed(Latest) = %+v", ch)
	}
}

// TestRunID: a run is found by its id or the start of it, in either case;
// a prefix of no run is not found, one of several is refused naming them.
func TestRunID(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	ids := []string{"ABCDEFGHIJKLMNOP", "ABCDEFGHIJKLMNO2", "ABCZZZZZZZZZZZZZ",
		"QRSTUVWXYZ234567", "ABD2222222222222", "ABD3333333333333",
		"ABD4444444444444", "ABD5555555555555", "ABD6666666666666",
		"ABD7777777777777", "ABDAAAAAAAAAAAAA"}
	for _, id := range ids {
		old := addRun(t, f.s, f.orders.ID, Passed)
		err := dbx.NamedExec(ctx, f.s.db,
			`UPDATE runs SET id = :id WHERE id = :old`,
			map[string]any{"id": id, "old": old})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		prefix, id string
		kind       error
		msg        string
	}{
		{prefix: "QRSTUVWXYZ234567", id: "QRSTUVWXYZ234567"},
		{prefix: "Q", id: "QRSTUVWXYZ234567"},
		{prefix: "abcz", id: "ABCZZZZZZZZZZZZZ"},
		{prefix: "ABCDEFGHIJKLMNOP", id: "ABCDEFGHIJKLMNOP"},
		{prefix: "abcdefghijklmno", kind: ErrInvalid,
			msg: "abcdefghijklmno is the start of the ids of 2 runs: " +
				"ABCDEFGHIJKLMNO2, ABCDEFGHIJKLMNOP; give more of the id"},
		{prefix: "ABD", kind: ErrInvalid,
			msg: "ABD is the start of the ids of 7 runs: ABD2222222222222, " +
				"ABD3333333333333, ABD4444444444444, ABD5555555555555, " +
				"ABD6666666666666 and 2 more; give more of the id"},
		{prefix: "Z", kind: ErrNotFound, msg: "no run Z"},
		{prefix: "QRSTUVWXYZ2345678", kind: ErrNotFound,
			msg: "no run QRSTUVWXYZ2345678"},
		{prefix: "A*", kind: ErrNotFound, msg: "no run A*"},
		{prefix: "A?", kind: ErrNotFound, msg: "no run A?"},
		{prefix: "AB%", kind: ErrNotFound, msg: "no run AB%"},
		{prefix: "", kind: ErrInvalid, msg: "a run id is needed"},
	} {
		id, err := f.s.RunID(ctx, tt.prefix)
		if tt.kind == nil {
			if err != nil || id != tt.id {
				t.Errorf("RunID(%q) = %q, %v; want %s", tt.prefix, id, err,
					tt.id)
			}
			continue
		}
		if !errors.Is(err, tt.kind) || err.Error() != tt.msg || id != "" {
			t.Errorf("RunID(%q) = %q, %v; want %v: %s", tt.prefix, id, err,
				tt.kind, tt.msg)
		}
	}
}
