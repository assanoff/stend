package history

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/assanoff/skit/dbx"
)

// testClock is the clock of a test store: it stands still until the test
// moves it.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

// newTestClock returns a clock that stands at 2026-12-19 10:00 UTC.
func newTestClock() *testClock {
	return &testClock{t: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)}
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// move moves the clock by d.
func (c *testClock) move(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// openTestStore opens a store in a new home of the test, on clock.
func openTestStore(t *testing.T, clock *testClock) *Store {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	s, err := Open(t.Context(), home, WithClock(clock.now))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// pragma returns the value of the pragma name of the store's database.
func pragma(t *testing.T, s *Store, name string) string {
	t.Helper()
	v, err := dbx.QueryOne[string](t.Context(), s.db, "PRAGMA "+name)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// TestOpen_NewHome: Open creates the home, runs/ and stend.db with the
// newest schema, in WAL mode, with foreign keys and a busy timeout of 10 s.
func TestOpen_NewHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "a", "home")
	s, err := Open(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	for _, name := range []string{"runs", "stend.db"} {
		if _, err := os.Stat(filepath.Join(home, name)); err != nil {
			t.Error(err)
		}
	}
	if s.Home() != home {
		t.Errorf("Home() = %q, want %q", s.Home(), home)
	}
	if got, want := s.RunDir("ABC"), filepath.Join(home, "runs", "ABC"); got != want {
		t.Errorf("RunDir() = %q, want %q", got, want)
	}
	v, err := schemaVersion(t.Context(), s.db)
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := latestVersion(); v != want || v < 1 {
		t.Errorf("schema version %d, want %d", v, want)
	}
	for name, want := range map[string]string{"journal_mode": "wal",
		"foreign_keys": "1", "busy_timeout": "10000"} {
		if got := pragma(t, s, name); got != want {
			t.Errorf("PRAGMA %s = %s, want %s", name, got, want)
		}
	}
	for _, table := range []string{"projects", "runs", "results", "envs"} {
		n, err := dbx.QueryOne[int](t.Context(), s.db,
			"SELECT count(*) FROM "+table)
		if err != nil || n != 0 {
			t.Errorf("%s: %d rows, %v", table, n, err)
		}
	}
}

// TestOpen_Reopen: a home opened again keeps what was written, and its
// schema is not migrated twice.
func TestOpen_Reopen(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	s, err := Open(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnsureProject(ctx, "orders", "/src/orders", true); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s, err = Open(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ps, err := s.Projects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || ps[0].Name != "orders" {
		t.Errorf("projects after reopening: %+v", ps)
	}
	n, err := dbx.QueryOne[int](ctx, s.db, "SELECT count(*) FROM "+
		versionTable+" WHERE version_id > 0")
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := latestVersion(); int64(n) != want {
		t.Errorf("%d migrations applied, want %d", n, want)
	}
}

// TestExists: a home holds a history once Open made it there; a missing
// home, or one with other files, holds none.
func TestExists(t *testing.T) {
	home := t.TempDir()
	missing := filepath.Join(home, "missing")
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), nil,
		0o644); err != nil {
		t.Fatal(err)
	}
	if Exists(home) || Exists(missing) {
		t.Fatalf("Exists before Open: %t, missing %t", Exists(home),
			Exists(missing))
	}
	s, err := Open(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if !Exists(home) {
		t.Error("Exists after Open: false")
	}
}

// TestOpen_NewerSchema: a database written by a newer stend is refused,
// and the message names both versions and the file.
func TestOpen_NewerSchema(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	s, err := Open(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	latest, _ := latestVersion()
	newer := latest + 1
	err = dbx.Exec(ctx, s.db, fmt.Sprintf("INSERT INTO %s "+
		"(version_id, is_applied) VALUES (%d, 1)", versionTable, newer))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	_, err = Open(ctx, home)
	if err == nil {
		t.Fatal("a newer schema was opened")
	}
	for _, want := range []string{filepath.Join(home, "stend.db"),
		fmt.Sprintf("schema version %d", newer),
		fmt.Sprintf("version %d of this stend", latest)} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not say %q", err, want)
		}
	}
}

// TestOpen_MigratesUnderLock: a database to migrate waits for the lock of
// stend.lock; a current one is opened without it.
func TestOpen_MigratesUnderLock(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	unlock, err := lock(ctx, filepath.Join(home, lockName))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		s, err := Open(ctx, home)
		if err == nil {
			err = s.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("Open did not wait for the lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := unlock(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	unlock, err = lock(ctx, filepath.Join(home, lockName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unlock() }()
	go func() {
		s, err := Open(ctx, home)
		if err == nil {
			err = s.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Open of a current database waited for the lock")
	}
}

// TestOpen_LockHeld: a lock that another process holds for longer than
// lockWait, as one stopped while it migrates, is an error of Open, and so
// is the end of its context while it waits.
func TestOpen_LockHeld(t *testing.T) {
	defer func(d time.Duration) { lockWait = d }(lockWait)
	lockWait = 100 * time.Millisecond
	home := t.TempDir()
	path := filepath.Join(home, lockName)
	unlock, err := lock(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unlock() }()

	began := time.Now()
	_, err = Open(t.Context(), home)
	want := "history: lock " + path + ": another stend has held it for " +
		"100ms while it migrates the history"
	if err == nil || err.Error() != want {
		t.Errorf("Open: %v, want %q", err, want)
	}
	if took := time.Since(began); took < lockWait || took > 5*time.Second {
		t.Errorf("Open gave up after %s, want %s", took, lockWait)
	}

	lockWait = time.Hour
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := Open(ctx, home); !errors.Is(err,
		context.DeadlineExceeded) {
		t.Errorf("Open with a context that ends: %v", err)
	}
}

// TestOpen_Unwritable: a home that cannot be created is an error of Open.
func TestOpen_Unwritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	_, err := Open(t.Context(), filepath.Join(dir, "home"))
	if err == nil || !strings.HasPrefix(err.Error(), "history: ") {
		t.Fatalf("Open of an unwritable home: %v", err)
	}
}

// Environment of TestHelperWriter, a child of TestOpen_ManyProcesses.
const (
	envChild = "STEND_TEST_HISTORY_CHILD" // number of the child
	envHome  = "STEND_TEST_HISTORY_HOME"  // the home it opens
	envGate  = "STEND_TEST_HISTORY_GATE"  // directory of ready-N and go
)

// writesPerChild is how many projects each child records.
const writesPerChild = 20

// TestHelperWriter is a child process of TestOpen_ManyProcesses: once all
// children are ready, it opens the home and records its projects and
// environments, then exits 0, or 1 after an error printed on stderr.
func TestHelperWriter(*testing.T) {
	child := os.Getenv(envChild)
	if child == "" {
		return
	}
	if err := writeAsChild(child); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// writeAsChild is the work of the child number child.
func writeAsChild(child string) error {
	gate := os.Getenv(envGate)
	ready := filepath.Join(gate, "ready-"+child)
	if err := os.WriteFile(ready, nil, 0o644); err != nil {
		return err
	}
	if err := waitFile(filepath.Join(gate, "go")); err != nil {
		return err
	}
	ctx := context.Background()
	s, err := Open(ctx, os.Getenv(envHome))
	if err != nil {
		return err
	}
	defer s.Close()
	until := time.Now().Add(time.Hour)
	for i := range writesPerChild {
		name := fmt.Sprintf("p%s-%d", child, i)
		dir := "/src/" + name
		if _, err := s.EnsureProject(ctx, "shared", dir, true); err != nil {
			return err
		}
		p, err := s.EnsureProject(ctx, name, dir, true)
		if err != nil {
			return err
		}
		id := "stend-" + name
		if err := s.EnsureEnv(ctx, id, p.ID, dir, ""); err != nil {
			return err
		}
		if err := s.Hold(ctx, id, until, ByUser); err != nil {
			return err
		}
	}
	return nil
}

// waitFile waits for the file at path to exist.
func waitFile(path string) error {
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		time.Sleep(time.Millisecond)
	}
	return fmt.Errorf("no %s after a minute", path)
}

// TestOpen_ManyProcesses: processes that open an empty home and write at
// the same time all succeed, with no migration or busy error, and nothing
// written is lost.
func TestOpen_ManyProcesses(t *testing.T) {
	const children = 8
	home := filepath.Join(t.TempDir(), "home")
	gate := t.TempDir()
	cmds := make([]*exec.Cmd, children)
	stderr := make([]bytes.Buffer, children)
	for i := range cmds {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperWriter$")
		cmd.Env = append(os.Environ(), envChild+"="+strconv.Itoa(i),
			envHome+"="+home, envGate+"="+gate)
		cmd.Stderr = &stderr[i]
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds[i] = cmd
		t.Cleanup(func() {
			if cmd.ProcessState == nil { // not waited for: the test failed
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
	}
	for i := range children {
		ready := filepath.Join(gate, "ready-"+strconv.Itoa(i))
		if err := waitFile(ready); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(gate, "go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var errs []error
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			errs = append(errs, fmt.Errorf("child %d: %w: %s", i, err,
				stderr[i].String()))
		}
	}
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()
	s, err := Open(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ps, err := s.Projects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := children*writesPerChild + 1; len(ps) != want {
		t.Errorf("%d projects, want %d", len(ps), want)
	}
	es, err := s.Envs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := children * writesPerChild; len(es) != want {
		t.Errorf("%d environments, want %d", len(es), want)
	}
	for _, e := range es {
		if e.Hold.By != ByUser || e.Hold.Until.IsZero() {
			t.Errorf("%s: hold %+v", e.ID, e.Hold)
		}
	}
	n, err := dbx.QueryOne[int](ctx, s.db, "SELECT count(*) FROM "+
		versionTable+" WHERE version_id > 0")
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := latestVersion(); int64(n) != want {
		t.Errorf("%d migrations applied, want %d", n, want)
	}
}
