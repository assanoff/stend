package history

import (
	"errors"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/assanoff/skit/dbx"
)

// Stands and processes of the run tests.
const (
	standA   = "stend-orders"   // the default stand of orders
	standB   = "stend-orders_b" // its copy b
	cliPID   = 4242             // a stend suite in a terminal
	agentPID = 777              // the agent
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
		Dir: "/src/orders", Stand: stand, Trigger: TriggerCLI, PID: pid})
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// queue records a queued run on stand.
func (f *runFixture) queue(stand string) Run {
	f.t.Helper()
	r, err := f.s.CreateRun(f.t.Context(), NewRun{ProjectID: f.orders.ID,
		Dir: "/src/orders", Stand: stand, Trigger: TriggerRerun})
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// claim claims the next run for the agent and returns its id, or "" when
// there is none.
func (f *runFixture) claim() string {
	f.t.Helper()
	r, ok, err := f.s.Claim(f.t.Context(), agentPID)
	if err != nil {
		f.t.Fatal(err)
	}
	if !ok {
		return ""
	}
	if r.Status != Running || r.PID != agentPID {
		f.t.Errorf("claimed run %s: %s by pid %d", r.ID, r.Status, r.PID)
	}
	return r.ID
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

// TestCreateRun: a queued run and a running run of the CLI are recorded
// with what was given, the time of the clock and new ids.
func TestCreateRun(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	t0 := f.clock.now()

	q, err := f.s.CreateRun(ctx, NewRun{ProjectID: f.orders.ID,
		Dir: "/src/orders", Stand: standB, Name: "b", Trigger: TriggerUI,
		RerunOf: "PREVIOUSRUN23456", Revision: "abc123", Dirty: true,
		StendVersion: "v1.2.3"})
	if err != nil {
		t.Fatal(err)
	}
	want := Run{ID: q.ID, ProjectID: f.orders.ID, Project: "orders",
		Dir: "/src/orders", Stand: standB, Name: "b", Status: Queued,
		Trigger: TriggerUI, RerunOf: "PREVIOUSRUN23456", Revision: "abc123",
		Dirty: true, StendVersion: "v1.2.3", CreatedAt: t0, UpdatedAt: t0}
	if !reflect.DeepEqual(q, want) {
		t.Errorf("queued run\n%+v, want\n%+v", q, want)
	}
	if !regexp.MustCompile(`^[A-Z2-7]{16}$`).MatchString(q.ID) {
		t.Errorf("id %q is not of the format of a run id", q.ID)
	}
	if got := f.run(q.ID); !reflect.DeepEqual(got, q) {
		t.Errorf("Run of the queued run\n%+v, want\n%+v", got, q)
	}

	f.clock.move(time.Second)
	c := f.cli("", cliPID)
	t1 := f.clock.now()
	want = Run{ID: c.ID, ProjectID: f.orders.ID, Project: "orders",
		Dir: "/src/orders", Status: Running, Trigger: TriggerCLI,
		PID: cliPID, AliveAt: t1, CreatedAt: t1, StartedAt: t1,
		UpdatedAt: t1}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("run of the CLI\n%+v, want\n%+v", c, want)
	}
	if c.ID == q.ID {
		t.Errorf("two runs with the id %s", c.ID)
	}
	if !q.Agent() || c.Agent() {
		t.Errorf("Agent() of a queued run %t, of a CLI run %t", q.Agent(),
			c.Agent())
	}
}

// TestCreateRun_Invalid: a run that cannot be executed as given is refused,
// and nothing is recorded.
func TestCreateRun_Invalid(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	ok := NewRun{ProjectID: f.orders.ID, Dir: "/src/orders", Stand: standA,
		Trigger: TriggerRerun}
	for _, tt := range []struct {
		name   string
		change func(*NewRun)
		kind   error
	}{
		{"no directory", func(n *NewRun) { n.Dir = "" }, ErrInvalid},
		{"no trigger", func(n *NewRun) { n.Trigger = "" }, ErrInvalid},
		{"unknown trigger", func(n *NewRun) { n.Trigger = "cron" }, ErrInvalid},
		{"negative pid", func(n *NewRun) { n.PID = -1 }, ErrInvalid},
		{"CLI without a pid", func(n *NewRun) { n.Trigger = TriggerCLI },
			ErrInvalid},
		{"rerun with a pid", func(n *NewRun) { n.PID = cliPID }, ErrInvalid},
		{"queued without a stand", func(n *NewRun) { n.Stand = "" },
			ErrInvalid},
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
// refused, naming that run; another stand, runs without a stand and queued
// runs are not; a stand is free again once its run ends or loses its
// process.
func TestCreateRun_BusyStand(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	first := f.cli(standA, cliPID)

	n := NewRun{ProjectID: f.orders.ID, Dir: "/wt/orders", Stand: standA,
		Trigger: TriggerCLI, PID: cliPID + 1}
	_, err := f.s.CreateRun(ctx, n)
	want := "stand stend-orders is busy: run " + first.ID +
		" is running on it (pid 4242)"
	if !errors.Is(err, ErrConflict) || err.Error() != want {
		t.Errorf("a second run on a busy stand: %v, want %q", err, want)
	}
	f.cli(standB, cliPID+2)
	f.cli("", cliPID+3)
	f.cli("", cliPID+4)
	f.queue(standA)

	f.finish(first.ID, Passed, "")
	second, err := f.s.CreateRun(ctx, n)
	if err != nil {
		t.Fatalf("a run on a stand whose run ended: %v", err)
	}

	// An agent's run makes the stand busy too.
	f.finish(second.ID, Failed, "")
	agent := f.claim()
	if _, err := f.s.CreateRun(ctx, n); !errors.Is(err, ErrConflict) ||
		!strings.Contains(err.Error(), agent) {
		t.Errorf("a run on a stand of the agent's run: %v", err)
	}

	// A run that lost its process is interrupted, and the stand is free.
	f.clock.move(StaleAfter + time.Millisecond)
	if _, err := f.s.CreateRun(ctx, n); err != nil {
		t.Fatalf("a run on a stand of a stale run: %v", err)
	}
	f.wantStatus(agent, Interrupted,
		"its process (pid 777) gave no heartbeat for 60 s")
}

// TestRunStates: every transition of a run, with the times and the error
// it ends with.
func TestRunStates(t *testing.T) {
	for _, tt := range []struct {
		name   string
		claim  bool // queue the run and claim it; false: a run of the CLI
		steps  func(*runFixture, string)
		status Status
		msg    string
	}{
		{name: "claimed, passed", claim: true, status: Passed,
			steps: func(f *runFixture, id string) { f.finish(id, Passed, "") }},
		{name: "cli, failed", status: Failed,
			steps: func(f *runFixture, id string) { f.finish(id, Failed, "") }},
		{name: "cli, aborted", status: Aborted, msg: "no suites",
			steps: func(f *runFixture, id string) {
				f.finish(id, Aborted, "no suites")
			}},
		{name: "claimed, canceled when it ends", claim: true,
			status: Canceled, msg: "suite exited with status 143",
			steps: func(f *runFixture, id string) {
				if _, err := f.s.RequestCancel(f.t.Context(), id); err != nil {
					f.t.Fatal(err)
				}
				f.finish(id, Aborted, "suite exited with status 143")
			}},
		{name: "claimed, canceled though it passed", claim: true,
			status: Canceled,
			steps: func(f *runFixture, id string) {
				if _, err := f.s.RequestCancel(f.t.Context(), id); err != nil {
					f.t.Fatal(err)
				}
				f.finish(id, Passed, "")
			}},
		{name: "ended interrupted by its process", claim: true,
			status: Interrupted, msg: "the server stopped",
			steps: func(f *runFixture, id string) {
				f.finish(id, Interrupted, "the server stopped")
			}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newRunFixture(t)
			var id string
			if tt.claim {
				id = f.queue(standA).ID
				f.clock.move(time.Second)
				if got := f.claim(); got != id {
					t.Fatalf("claimed %q, want %s", got, id)
				}
			} else {
				id = f.cli(standA, cliPID).ID
			}
			started := f.clock.now()
			f.clock.move(time.Minute / 2)
			tt.steps(f, id)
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

// TestRunStates_Queued: a queued run is canceled at once; it never ran.
func TestRunStates_Queued(t *testing.T) {
	f := newRunFixture(t)
	q := f.queue(standA)
	f.clock.move(time.Second)
	r, err := f.s.RequestCancel(t.Context(), q.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := f.clock.now()
	if r.Status != Canceled || !r.CancelRequested || r.PID != 0 ||
		!r.StartedAt.IsZero() || !r.FinishedAt.Equal(now) ||
		!r.UpdatedAt.Equal(now) {
		t.Errorf("canceled queued run %+v", r)
	}
	if got := f.claim(); got != "" {
		t.Errorf("claimed the canceled run %s", got)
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

// TestLateWrites: once a run has ended, interrupted, canceled or finished,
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
		{"canceled", func(f *runFixture) Run {
			id := f.queue(standA).ID
			f.claim()
			if _, err := f.s.RequestCancel(f.t.Context(), id); err != nil {
				f.t.Fatal(err)
			}
			f.finish(id, Aborted, "")
			return f.run(id)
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
				"SetRevision": func() (bool, error) {
					return f.s.SetRevision(ctx, r.ID, "abc123", true)
				},
				"SetGroup": func() (bool, error) {
					return f.s.SetGroup(ctx, r.ID, r.PID, 5000)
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
	for _, status := range []Status{Queued, Running, "", "done"} {
		_, err := f.s.FinishRun(t.Context(), r.ID, status, "")
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("FinishRun(%q): %v", status, err)
		}
	}
	f.wantStatus(r.ID, Running, "")
	if _, _, err := f.s.Claim(t.Context(), 0); !errors.Is(err, ErrInvalid) {
		t.Errorf("Claim by pid 0: %v", err)
	}
}

// TestClaim_Order: the agent claims the queued runs by the time they were
// queued, then in the order they were queued in.
func TestClaim_Order(t *testing.T) {
	f := newRunFixture(t)
	later := f.queue("stend-x").ID
	f.clock.move(-time.Minute)
	first := f.queue("stend-y").ID
	second := f.queue("stend-z").ID
	f.clock.move(2 * time.Minute)

	for i, want := range []string{first, second, later, ""} {
		if got := f.claim(); got != want {
			t.Errorf("claim %d: %q, want %q", i, got, want)
		}
	}
	r := f.run(first)
	now := f.clock.now()
	if !r.StartedAt.Equal(now) || !r.AliveAt.Equal(now) ||
		!r.UpdatedAt.Equal(now) {
		t.Errorf("claimed run %+v", r)
	}
}

// TestClaim_Stands: a stand runs one run at a time, the agent's or the
// CLI's; different stands run at the same time; a held stand waits for its
// hold to end; a stand whose run lost its process is free.
func TestClaim_Stands(t *testing.T) {
	t.Run("one run per stand", func(t *testing.T) {
		f := newRunFixture(t)
		a1 := f.queue(standA).ID
		a2 := f.queue(standA).ID
		b1 := f.queue(standB).ID
		for i, want := range []string{a1, b1, ""} {
			if got := f.claim(); got != want {
				t.Errorf("claim %d: %q, want %q", i, got, want)
			}
		}
		f.finish(a1, Passed, "")
		if got := f.claim(); got != a2 {
			t.Errorf("claim after the end of %s: %q, want %s", a1, got, a2)
		}
	})
	t.Run("a stand busy with a run of the CLI", func(t *testing.T) {
		f := newRunFixture(t)
		c := f.cli(standA, cliPID)
		a := f.queue(standA).ID
		if got := f.claim(); got != "" {
			t.Errorf("claimed %s on a busy stand", got)
		}
		f.finish(c.ID, Failed, "")
		if got := f.claim(); got != a {
			t.Errorf("claim after the CLI run: %q, want %s", got, a)
		}
	})
	t.Run("held", func(t *testing.T) {
		f := newRunFixture(t)
		ctx := t.Context()
		a := f.queue(standA).ID
		until := f.clock.now().Add(30 * time.Minute)
		if err := f.s.Hold(ctx, standA, until, "FAILEDRUN2345678"); err != nil {
			t.Fatal(err)
		}
		b := f.queue(standB).ID
		if got := f.claim(); got != b {
			t.Errorf("claim with %s held: %q, want %s", standA, got, b)
		}
		f.clock.move(29 * time.Minute)
		if got := f.claim(); got != "" {
			t.Errorf("claimed %s on a held stand", got)
		}
		f.clock.move(time.Minute)
		if got := f.claim(); got != a {
			t.Errorf("claim once the hold ended: %q, want %s", got, a)
		}

		// A person's hold too; releasing it frees the stand.
		f.finish(a, Passed, "")
		a = f.queue(standA).ID
		until = f.clock.now().Add(2 * time.Hour)
		if err := f.s.Hold(ctx, standA, until, ByUser); err != nil {
			t.Fatal(err)
		}
		if got := f.claim(); got != "" {
			t.Errorf("claimed %s on a stand a person holds", got)
		}
		if _, err := f.s.Release(ctx, standA, ""); err != nil {
			t.Fatal(err)
		}
		if got := f.claim(); got != a {
			t.Errorf("claim once released: %q, want %s", got, a)
		}
	})
	t.Run("a stand whose run lost its process", func(t *testing.T) {
		f := newRunFixture(t)
		c := f.cli(standA, cliPID)
		a := f.queue(standA).ID
		f.clock.move(StaleAfter + time.Millisecond)
		if got := f.claim(); got != a {
			t.Errorf("claim on a stand of a stale run: %q, want %s", got, a)
		}
		f.wantStatus(c.ID, Interrupted,
			"its process (pid 4242) gave no heartbeat for 60 s")
	})
}

// TestClaim_Concurrent: agents that claim at the same time claim every run
// once.
func TestClaim_Concurrent(t *testing.T) {
	f := newRunFixture(t)
	const runs, agents = 30, 6
	for i := range runs {
		f.queue("stend-s" + strconv.Itoa(i))
	}
	var (
		mu      sync.Mutex
		claimed = map[string]int{}
		wg      sync.WaitGroup
		errs    = make(chan error, agents)
	)
	for a := range agents {
		wg.Go(func() {
			for {
				r, ok, err := f.s.Claim(t.Context(), agentPID+a)
				if err != nil {
					errs <- err
					return
				}
				if !ok {
					return
				}
				mu.Lock()
				claimed[r.ID]++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if len(claimed) != runs {
		t.Errorf("%d runs claimed, want %d", len(claimed), runs)
	}
	for id, n := range claimed {
		if n != 1 {
			t.Errorf("run %s claimed %d times", id, n)
		}
	}
}

// TestClaim_Running: the agent claims no run of a stand of a run it still
// executes, though that run has ended, and its sweep leaves the runs it
// executes running whatever their heartbeat.
func TestClaim_Running(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	first := f.queue(standA).ID
	next := f.queue(standA).ID
	other := f.queue(standB).ID
	if got := f.claim(); got != first {
		t.Fatalf("claimed %s, want %s", got, first)
	}
	f.finish(first, Failed, "")
	r, ok, err := f.s.Claim(ctx, agentPID, first)
	if err != nil || !ok || r.ID != other {
		t.Fatalf("Claim with %s executed: %s %t %v, want %s", first, r.ID,
			ok, err, other)
	}
	f.clock.move(StaleAfter + time.Second)
	if _, _, err := f.s.Claim(ctx, agentPID, first, other); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(other, Running, "")
	f.wantStatus(next, Queued, "")
	if got := f.claim(); got != next {
		t.Errorf("claimed %q once %s is done, want %s", got, first, next)
	}
	f.wantStatus(other, Interrupted, "its process (pid 777) gave no "+
		"heartbeat for 60 s")
}

// TestUnclaim: a claimed run that has no child yet goes back to the queue
// as it was; a run of another agent, one with a child or one that ended
// stays.
func TestUnclaim(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	id := f.queue(standA).ID
	f.claim()
	f.clock.move(time.Second)
	if err := f.s.Unclaim(ctx, id, agentPID+1); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(id, Running, "")
	if err := f.s.Unclaim(ctx, id, agentPID); err != nil {
		t.Fatal(err)
	}
	r := f.wantStatus(id, Queued, "")
	if r.PID != 0 || !r.StartedAt.IsZero() || !r.AliveAt.IsZero() ||
		!r.UpdatedAt.Equal(f.clock.now()) {
		t.Errorf("unclaimed run %+v", r)
	}
	if got := f.claim(); got != id {
		t.Fatalf("claimed %q, want %s again", got, id)
	}
	if ok, err := f.s.SetGroup(ctx, id, agentPID, 999); err != nil || !ok {
		t.Fatalf("SetGroup: %t, %v", ok, err)
	}
	if err := f.s.Unclaim(ctx, id, agentPID); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(id, Running, "")
}

// TestInterruptStale_Keep: the runs the caller keeps stay running; a
// sweep that finds nothing stale writes nothing.
func TestInterruptStale_Keep(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	kept := f.cli(standA, cliPID).ID
	stale := f.cli(standB, cliPID+1).ID
	f.clock.move(time.Second)
	if n, err := f.s.InterruptStale(ctx); err != nil || n != 0 {
		t.Fatalf("InterruptStale of live runs: %d, %v", n, err)
	}
	if r := f.run(stale); !r.UpdatedAt.Equal(r.CreatedAt) {
		t.Errorf("a sweep of nothing wrote: updated at %v", r.UpdatedAt)
	}
	f.clock.move(StaleAfter)
	if n, err := f.s.InterruptStale(ctx, kept); err != nil || n != 1 {
		t.Fatalf("InterruptStale: %d, %v", n, err)
	}
	f.wantStatus(kept, Running, "")
	f.wantStatus(stale, Interrupted, "its process (pid 4243) gave no "+
		"heartbeat for 60 s")
}

// TestRequestCancel: a queued run is canceled at once, a running run of
// the agent asked to stop; a running run of the CLI and a run that ended
// are refused, an unknown run is not found.
func TestRequestCancel(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()

	id := f.queue(standA).ID
	f.claim()
	f.clock.move(time.Second)
	r, err := f.s.RequestCancel(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != Running || !r.CancelRequested ||
		!r.UpdatedAt.Equal(f.clock.now()) || !r.FinishedAt.IsZero() {
		t.Errorf("agent run after a cancel request %+v", r)
	}
	f.clock.move(time.Second)
	again, err := f.s.RequestCancel(ctx, id)
	if err != nil || !reflect.DeepEqual(again, r) {
		t.Errorf("a second request changed the run: %+v, %v", again, err)
	}
	f.finish(id, Aborted, "")
	f.wantStatus(id, Canceled, "")

	_, err = f.s.RequestCancel(ctx, id)
	if !errors.Is(err, ErrConflict) ||
		err.Error() != "run "+id+" has ended: canceled" {
		t.Errorf("cancel of a canceled run: %v", err)
	}

	c := f.cli(standB, cliPID)
	_, err = f.s.RequestCancel(ctx, c.ID)
	want := "run " + c.ID + " runs in a terminal: stop it with Ctrl-C in " +
		"its terminal (pid 4242)"
	if !errors.Is(err, ErrConflict) || err.Error() != want {
		t.Errorf("cancel of a CLI run: %v, want %q", err, want)
	}
	if got := f.run(c.ID); got.CancelRequested || got.Status != Running {
		t.Errorf("CLI run after a refused cancel %+v", got)
	}

	_, err = f.s.RequestCancel(ctx, "NOSUCHRUN")
	if !errors.Is(err, ErrNotFound) || err.Error() != "no run NOSUCHRUN" {
		t.Errorf("cancel of an unknown run: %v", err)
	}

	// A run whose process is gone has ended, interrupted.
	f.finish(c.ID, Passed, "")
	id = f.queue(standA).ID
	f.claim()
	f.clock.move(StaleAfter + time.Millisecond)
	_, err = f.s.RequestCancel(ctx, id)
	if !errors.Is(err, ErrConflict) || !strings.HasSuffix(err.Error(),
		"has ended: interrupted") {
		t.Errorf("cancel of a stale run: %v", err)
	}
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
	queued := f.queue(standA).ID
	f.clock.move(time.Second)
	passed := addRun(t, f.s, users.ID, Passed)
	f.clock.move(time.Second)
	running := addRun(t, f.s, users.ID, Running)

	for _, tt := range []struct {
		filter RunFilter
		want   []string
	}{
		{RunFilter{}, []string{running, passed, queued, failed}},
		{RunFilter{Project: "orders"}, []string{queued, failed}},
		{RunFilter{Project: "users", Status: Passed}, []string{passed}},
		{RunFilter{Status: Queued}, []string{queued}},
		{RunFilter{Stand: standA}, []string{queued}},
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
	f.queue(standA)
	newest := f.queue(standB).ID // the same millisecond, later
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
			Dir: "/src", Trigger: TriggerCLI, PID: cliPID})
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
	b := f.queue(standB).ID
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
	until := f.clock.now().Add(time.Hour)
	if err := f.s.Hold(ctx, standB, until, ByUser); err != nil {
		t.Fatal(err)
	}
	ch, runs, envs = changed(next)
	if !reflect.DeepEqual(runs, []string{a}) ||
		!reflect.DeepEqual(envs, []string{standB}) {
		t.Errorf("changes after a result and a hold: runs %v, envs %v",
			runs, envs)
	}
	if ch.Runs[0].Failed != 1 || !ch.Envs[0].Hold.Until.Equal(until) {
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
	b := f.queue(standB)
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

// TestRerun: a rerun queues a run of the same project, directory, stand
// and copy, which the agent then claims; it ends the hold a failed run
// left on the stand and keeps a person's, and brings a hidden project
// back. A run without a stand and a trigger of the CLI are refused.
func TestRerun(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()

	q, err := f.s.CreateRun(ctx, NewRun{ProjectID: f.orders.ID,
		Dir: "/src/orders", Stand: standB, Name: "b",
		Trigger: TriggerRerun})
	if err != nil {
		t.Fatal(err)
	}
	failed := q.ID
	f.claim()
	f.finish(failed, Failed, "")
	held := f.clock.now().Add(30 * time.Minute)
	if err := f.s.Hold(ctx, standB, held, failed); err != nil {
		t.Fatal(err)
	}
	f.clock.move(time.Second)
	r, err := f.s.Rerun(ctx, failed, TriggerUI, "v1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	want := Run{ID: r.ID, ProjectID: f.orders.ID, Project: "orders",
		Dir: "/src/orders", Stand: standB, Name: "b", Status: Queued,
		Trigger: TriggerUI, RerunOf: failed, StendVersion: "v1.2.3",
		CreatedAt: f.clock.now(), UpdatedAt: f.clock.now()}
	if !reflect.DeepEqual(r, want) {
		t.Errorf("rerun\n got %+v\nwant %+v", r, want)
	}
	if r.ID == failed || !isRunID(r.ID) {
		t.Errorf("rerun id %q", r.ID)
	}
	if h, ok, err := f.s.Held(ctx, standB, f.clock.now()); err != nil || ok {
		t.Errorf("the hold of the failed run stays: %+v, %v", h, err)
	}
	if got := f.claim(); got != r.ID {
		t.Errorf("claimed %q, want the rerun %s", got, r.ID)
	}

	// A person's hold stays, and the rerun waits for it.
	f.finish(r.ID, Failed, "")
	person := Hold{Until: f.clock.now().Add(time.Hour), By: ByUser}
	if err := f.s.Hold(ctx, standB, person.Until, person.By); err != nil {
		t.Fatal(err)
	}
	r2, err := f.s.Rerun(ctx, r.ID, TriggerRerun, "v1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	if r2.Trigger != TriggerRerun || r2.RerunOf != r.ID {
		t.Errorf("rerun of a rerun %+v", r2)
	}
	if h, ok, err := f.s.Held(ctx, standB, f.clock.now()); err != nil ||
		!ok || h != person {
		t.Errorf("a person's hold after a rerun: %+v, %t, %v", h, ok, err)
	}
	if got := f.claim(); got != "" {
		t.Errorf("claimed %s on a stand a person holds", got)
	}

	// A hidden project comes back with its rerun.
	if _, err := f.s.RequestCancel(ctx, r2.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.RemoveProject(ctx, "orders"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Rerun(ctx, r2.ID, TriggerUI, ""); err != nil {
		t.Fatal(err)
	}
	ps, err := f.s.Projects(ctx)
	if err != nil || names(ps) != "orders" {
		t.Errorf("projects after a rerun of a hidden one: %s, %v",
			names(ps), err)
	}

	noStand := f.cli("", cliPID)
	_, err = f.s.Rerun(ctx, noStand.ID, TriggerUI, "")
	if !errors.Is(err, ErrInvalid) ||
		!strings.Contains(err.Error(), "without .stend/stend.yaml") {
		t.Errorf("rerun of a run without a stand: %v", err)
	}
	if _, err := f.s.Rerun(ctx, failed, TriggerCLI, ""); !errors.Is(err,
		ErrInvalid) {
		t.Errorf("rerun by the CLI trigger: %v", err)
	}
	if _, err := f.s.Rerun(ctx, "NOSUCHRUN", TriggerUI, ""); !errors.Is(err,
		ErrNotFound) {
		t.Errorf("rerun of an unknown run: %v", err)
	}
	if n, err := f.s.Runs(ctx, RunFilter{}); err != nil || len(n) != 5 {
		t.Errorf("runs after the refusals: %d, %v; want 5", len(n), err)
	}
}

// TestRerun_WhileRunning: a rerun queued while its run still runs keeps
// that run from holding the stand when it fails, as a rerun after the
// failure would end the hold: the agent claims the rerun at once. A rerun
// canceled before the failure keeps nothing.
func TestRerun_WhileRunning(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	f.queue(standB)
	running := f.claim()
	r, err := f.s.Rerun(ctx, running, TriggerUI, "")
	if err != nil {
		t.Fatal(err)
	}
	f.finish(running, Failed, "")
	until := f.clock.now().Add(30 * time.Minute)
	if err := f.s.Hold(ctx, standB, until, running); err != nil {
		t.Fatal(err)
	}
	if h, ok, err := f.s.Held(ctx, standB, f.clock.now()); err != nil || ok {
		t.Errorf("held with a rerun in the queue: %+v, %v", h, err)
	}
	if got := f.claim(); got != r.ID {
		t.Errorf("claimed %q, want the rerun %s", got, r.ID)
	}

	r2, err := f.s.Rerun(ctx, r.ID, TriggerUI, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.RequestCancel(ctx, r2.ID); err != nil {
		t.Fatal(err)
	}
	f.finish(r.ID, Failed, "")
	if err := f.s.Hold(ctx, standB, until, r.ID); err != nil {
		t.Fatal(err)
	}
	want := Hold{Until: until, By: r.ID}
	if h, ok, err := f.s.Held(ctx, standB, f.clock.now()); err != nil ||
		!ok || h != want {
		t.Errorf("hold after a canceled rerun: %+v, %t, %v; want %+v", h, ok,
			err, want)
	}
}

// TestSetRevision: a running run gets the revision of its sources and
// whether they were dirty, as a change the pages show.
func TestSetRevision(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	id := f.queue(standA).ID
	f.claim()
	f.clock.move(time.Second)
	if ok, err := f.s.SetRevision(ctx, id, "abc123", true); err != nil ||
		!ok {
		t.Fatalf("SetRevision: %t, %v", ok, err)
	}
	r := f.run(id)
	if r.Revision != "abc123" || !r.Dirty ||
		!r.UpdatedAt.Equal(f.clock.now()) {
		t.Errorf("run after SetRevision: %q, dirty %t, updated at %s",
			r.Revision, r.Dirty, r.UpdatedAt)
	}
	if ok, err := f.s.SetRevision(ctx, id, "", false); err != nil || !ok {
		t.Fatalf("SetRevision outside git: %t, %v", ok, err)
	}
	if r := f.run(id); r.Revision != "" || r.Dirty {
		t.Errorf("run outside git: %q, dirty %t", r.Revision, r.Dirty)
	}
	if ok, err := f.s.SetRevision(ctx, "NOSUCHRUN", "abc", false); err !=
		nil || ok {
		t.Errorf("SetRevision of an unknown run: %t, %v", ok, err)
	}
}

// TestGroups: the agent records the process group of the child of its
// running run without a change the pages see, and forgets it in any state;
// the orphans are the runs with a group whose agent went away, interrupted
// or without a heartbeat for StaleAfter.
func TestGroups(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	orphans := func() []string {
		t.Helper()
		runs, err := f.s.Orphans(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range runs {
			ids = append(ids, r.ID)
		}
		return ids
	}

	a := f.queue(standA).ID
	b := f.queue(standB).ID
	f.claim()
	f.claim()
	before := f.run(a)
	f.clock.move(time.Second)
	if ok, err := f.s.SetGroup(ctx, a, agentPID, 5001); err != nil || !ok {
		t.Fatalf("SetGroup: %t, %v", ok, err)
	}
	if ok, err := f.s.SetGroup(ctx, b, agentPID+1, 5002); err != nil || ok {
		t.Errorf("SetGroup by another agent: %t, %v", ok, err)
	}
	if _, err := f.s.SetGroup(ctx, b, agentPID, 0); !errors.Is(err,
		ErrInvalid) {
		t.Errorf("SetGroup of group 0: %v", err)
	}
	if ok, err := f.s.SetGroup(ctx, b, agentPID, 5002); err != nil || !ok {
		t.Fatalf("SetGroup: %t, %v", ok, err)
	}
	r := f.run(a)
	if r.PGID != 5001 || !r.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("run with a group: pgid %d, updated at %s, want 5001 at %s",
			r.PGID, r.UpdatedAt, before.UpdatedAt)
	}
	if got := orphans(); len(got) != 0 {
		t.Errorf("orphans of a live agent: %q", got)
	}

	// Exactly StaleAfter without a heartbeat is alive; a millisecond more
	// is an orphan, and so is an interrupted run with its group.
	f.clock.move(StaleAfter - time.Second)
	if _, err := f.s.Beat(ctx, b, agentPID); err != nil {
		t.Fatal(err)
	}
	if got := orphans(); len(got) != 0 {
		t.Errorf("orphans at %s: %q", StaleAfter, got)
	}
	f.clock.move(time.Millisecond)
	if got := orphans(); !slices.Equal(got, []string{a}) {
		t.Errorf("orphans of a stale run: %q, want %s", got, a)
	}
	f.clock.move(StaleAfter)
	if _, err := f.s.InterruptStale(ctx); err != nil {
		t.Fatal(err)
	}
	if got := orphans(); !slices.Equal(got, []string{a, b}) {
		t.Errorf("orphans of interrupted runs: %q, want %s, %s", got, a, b)
	}
	if err := f.s.ClearGroup(ctx, a); err != nil {
		t.Fatal(err)
	}
	if got := orphans(); !slices.Equal(got, []string{b}) {
		t.Errorf("orphans after ClearGroup: %q, want %s", got, b)
	}
	if r := f.run(a); r.PGID != 0 || r.Status != Interrupted {
		t.Errorf("run after ClearGroup: pgid %d, %s", r.PGID, r.Status)
	}

	// An ended run with a group is not an orphan: its child ended it.
	c := f.queue(standA).ID
	f.claim()
	if _, err := f.s.SetGroup(ctx, c, agentPID, 5003); err != nil {
		t.Fatal(err)
	}
	f.finish(c, Passed, "")
	if got := orphans(); !slices.Equal(got, []string{b}) {
		t.Errorf("orphans with a passed run: %q, want %s", got, b)
	}
	if err := f.s.ClearGroup(ctx, c); err != nil {
		t.Fatal(err)
	}
	if r := f.run(c); r.PGID != 0 || r.Status != Passed {
		t.Errorf("passed run after ClearGroup: pgid %d, %s", r.PGID,
			r.Status)
	}
}
