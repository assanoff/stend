package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/history"
)

// day is a day of the clock of the tests.
const day = 24 * time.Hour

// retentionBed is a history on a clock of the test with the project
// orders.
type retentionBed struct {
	t       *testing.T
	store   *history.Store
	clock   time.Time
	project int64
}

// newRetentionBed returns a retentionBed in home.
func newRetentionBed(t *testing.T, home string) *retentionBed {
	t.Helper()
	b := &retentionBed{t: t,
		clock: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)}
	s, err := history.Open(t.Context(), home, history.WithClock(b.now))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	p, err := s.EnsureProject(t.Context(), "orders", "/src/orders", false)
	if err != nil {
		t.Fatal(err)
	}
	b.store, b.project = s, p.ID
	return b
}

func (b *retentionBed) now() time.Time { return b.clock }

// run records a running run of the CLI by pid, with a report in its
// directory, and ends it with status unless that is running.
func (b *retentionBed) run(pid int, status history.Status) string {
	b.t.Helper()
	ctx := b.t.Context()
	r, err := b.store.CreateRun(ctx, history.NewRun{ProjectID: b.project,
		Dir: "/src/orders", Trigger: history.TriggerCLI, PID: pid})
	if err != nil {
		b.t.Fatal(err)
	}
	dir := filepath.Join(b.store.RunDir(r.ID), "report")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		b.t.Fatal(err)
	}
	if status != history.Running {
		if _, err := b.store.FinishRun(ctx, r.ID, status, ""); err != nil {
			b.t.Fatal(err)
		}
	}
	return r.ID
}

// wantFiles checks whether the directory of each run is there.
func (b *retentionBed) wantFiles(want map[string]bool) {
	b.t.Helper()
	for id, kept := range want {
		_, err := os.Stat(b.store.RunDir(id))
		if kept != (err == nil) {
			b.t.Errorf("files of %s: %v, want kept %t", id, err, kept)
		}
	}
}

// TestRetention: the files of the runs that ended longer ago than the
// retention go, on the clock of the job; those of a run that is still
// running stay, however old it is, and the rows stay.
func TestRetention(t *testing.T) {
	b := newRetentionBed(t, t.TempDir())
	running := b.run(1, history.Running)
	old := b.run(2, history.Passed)
	b.clock = b.clock.Add(20 * day)
	recent := b.run(3, history.Failed)
	b.clock = b.clock.Add(15 * day) // old ended 35 days ago, recent 15
	r := retention{store: b.store, keep: 30 * day, now: b.now, log: quiet}

	if err := r.sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	b.wantFiles(map[string]bool{running: true, old: false, recent: true})
	if _, err := b.store.Run(t.Context(), old); err != nil {
		t.Errorf("the row of %s: %v", old, err)
	}

	b.clock = b.clock.Add(15 * day) // recent ended exactly 30 days ago
	if err := r.sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	b.wantFiles(map[string]bool{running: true, recent: true})
	b.clock = b.clock.Add(time.Millisecond)
	if err := r.sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	b.wantFiles(map[string]bool{running: true, recent: false})
}

// TestRetention_AtStart: the server removes the files of old runs as it
// starts, and keeps those of recent ones.
func TestRetention_AtStart(t *testing.T) {
	home := t.TempDir()
	b := newRetentionBed(t, home)
	b.clock = time.Now().Add(-31 * day)
	old := b.run(1, history.Passed)
	b.clock = time.Now()
	recent := b.run(2, history.Passed)

	s := newServer(t, Config{Home: home, Retention: 30 * day})
	start(t, s)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(b.store.RunDir(old)); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the files of %s are kept after the start", old)
		}
		time.Sleep(10 * time.Millisecond)
	}
	b.wantFiles(map[string]bool{recent: true})
}
