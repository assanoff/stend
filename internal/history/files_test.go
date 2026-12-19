package history

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// mkRunFiles writes a report of the run id into its directory.
func mkRunFiles(t *testing.T, s *Store, id string) {
	t.Helper()
	dir := filepath.Join(s.RunDir(id), "report")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("ok"), 0o644)
	if err != nil {
		t.Fatal(err)
	}
}

// runsLeft returns the names in runs/ of the store's home.
func runsLeft(t *testing.T, s *Store) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(s.Home(), runsDir))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// removeFiles calls RemoveFiles with t and checks how many it removed.
func (f *runFixture) removeFiles(t time.Time, want int) {
	f.t.Helper()
	n, err := f.s.RemoveFiles(f.t.Context(), t)
	if err != nil || n != want {
		f.t.Errorf("RemoveFiles(%s) = %d, %v; want %d", t, n, err, want)
	}
}

// TestRemoveFiles: the directories of the runs that ended before the time
// go, with whatever they hold; the rows and results stay. Runs that have
// not ended, directories of runs the history does not know and other
// entries of runs/ stay.
func TestRemoveFiles(t *testing.T) {
	f := newRunFixture(t)
	ctx := t.Context()
	t0 := f.clock.now()

	passed := f.cli("", 1)
	if _, err := f.s.AddResult(ctx, passed.ID, Result{
		File: "tests/a/01.create.hurl", OK: true}); err != nil {
		t.Fatal(err)
	}
	f.finish(passed.ID, Passed, "")
	failed := f.cli("", 2)
	f.clock.move(10 * time.Minute)
	t1 := f.clock.now()
	f.finish(failed.ID, Failed, "")
	canceled := f.queue(standA)
	if _, err := f.s.RequestCancel(ctx, canceled.ID); err != nil {
		t.Fatal(err)
	}
	running := f.cli(standB, 3)
	queued := f.queue(standA)
	never := f.cli("", 4) // ended long ago, with no files
	f.finish(never.ID, Passed, "")

	for _, r := range []Run{passed, failed, canceled, running, queued} {
		mkRunFiles(t, f.s, r.ID)
	}
	runs := filepath.Join(f.s.Home(), runsDir)
	const unknown = "ZZZZZZZZZZZZZZZZ"
	for _, dir := range []string{unknown, "notes"} {
		if err := os.Mkdir(filepath.Join(runs, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A file named as a run is not the directory of one.
	const file = "FILEFILEFILEFILE"
	err := os.WriteFile(filepath.Join(runs, file), nil, 0o644)
	if err != nil {
		t.Fatal(err)
	}

	f.removeFiles(t0, 0) // ended at t0: not before it
	f.removeFiles(t1, 1)
	want := []string{file, canceled.ID, failed.ID, queued.ID,
		running.ID, unknown, "notes"}
	slices.Sort(want)
	if got := runsLeft(t, f.s); !slices.Equal(got, want) {
		t.Errorf("runs/ holds %v, want %v", got, want)
	}
	r := f.run(passed.ID)
	if r.Status != Passed || len(r.Results) != 1 {
		t.Errorf("run %s after its files went: %s with %d results",
			r.ID, r.Status, len(r.Results))
	}

	f.removeFiles(t1.Add(time.Millisecond), 2)
	f.removeFiles(t1.Add(time.Millisecond), 0)

	// The running run loses its process: it ends at its last heartbeat.
	f.clock.move(StaleAfter + time.Millisecond)
	if _, err := f.s.InterruptStale(ctx); err != nil {
		t.Fatal(err)
	}
	f.removeFiles(f.clock.now(), 1)
	want = []string{file, queued.ID, unknown, "notes"}
	slices.Sort(want)
	if got := runsLeft(t, f.s); !slices.Equal(got, want) {
		t.Errorf("runs/ holds %v, want %v", got, want)
	}
}

// TestRemoveFiles_Error: a directory that cannot be removed is an error
// naming it, and the others go all the same.
func TestRemoveFiles_Error(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes what it cannot write")
	}
	f := newRunFixture(t)
	stuck, gone := f.cli("", 1), f.cli("", 2)
	for _, r := range []Run{stuck, gone} {
		f.finish(r.ID, Passed, "")
		mkRunFiles(t, f.s, r.ID)
	}
	locked := filepath.Join(f.s.RunDir(stuck.ID), "report")
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	n, err := f.s.RemoveFiles(t.Context(), f.clock.now().Add(time.Second))
	if n != 1 || err == nil {
		t.Fatalf("RemoveFiles = %d, %v; want 1 and an error", n, err)
	}
	if _, err := os.Stat(f.s.RunDir(gone.ID)); !os.IsNotExist(err) {
		t.Errorf("files of %s: %v, want them removed", gone.ID, err)
	}
	if _, err := os.Stat(locked); err != nil {
		t.Errorf("files of %s: %v, want them kept", stuck.ID, err)
	}
}

// TestIsRunID: an id of hurl.NewRunID, and nothing else.
func TestIsRunID(t *testing.T) {
	tests := map[string]bool{
		"ABCDEFGHIJKLMNOP":  true,
		"ABCDEFGHIJKLM234":  true,
		"ABCDEFGHIJKLMNO":   false, // too short
		"ABCDEFGHIJKLMNOPQ": false, // too long
		"abcdefghijklmnop":  false,
		"ABCDEFGHIJKLMNO1":  false, // 1 is not base32
		"..":                false,
		"":                  false,
	}
	for name, want := range tests {
		if got := isRunID(name); got != want {
			t.Errorf("isRunID(%q) = %t, want %t", name, got, want)
		}
	}
}

// TestOpenRunDir: the directory of the files of a run opens as a root
// that keeps reads inside it; an id that is not one and a run without
// files are not found.
func TestOpenRunDir(t *testing.T) {
	s := openTestStore(t, newTestClock())
	const id = "ABCDEFGHIJKLMNOP"
	mkRunFiles(t, s, id)
	secret := filepath.Join(s.Home(), "secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := os.Symlink(secret, filepath.Join(s.RunDir(id), "leak.txt"))
	if err != nil {
		t.Fatal(err)
	}

	root, err := s.OpenRunDir(id)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if b, err := fs.ReadFile(root.FS(), "report/index.html"); err != nil ||
		string(b) != "ok" {
		t.Errorf("report/index.html: %q, %v", b, err)
	}
	for _, name := range []string{"leak.txt", "../../secret.txt"} {
		if b, err := root.ReadFile(name); err == nil {
			t.Errorf("%s read out of the run's directory: %q", name, b)
		}
	}

	if err := os.MkdirAll(filepath.Join(s.Home(), runsDir, "lower"),
		0o755); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"lower", "ABCDEFGHIJKLMNO1", "..", "",
		"QRSTUVWXYZ234567"} {
		if r, err := s.OpenRunDir(bad); !errors.Is(err, ErrNotFound) {
			if r != nil {
				_ = r.Close()
			}
			t.Errorf("OpenRunDir(%q): %v, want not found", bad, err)
		}
	}
}

// TestOpenLog: the log of a run is made with the directory of the run and
// appended to by every opening; an id that is not one is refused.
func TestOpenLog(t *testing.T) {
	s := openTestStore(t, newTestClock())
	const id = "ABCDEFGHIJKLMNOP"
	for _, line := range []string{"up\n", "suite\n"} {
		f, err := s.OpenLog(id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(line); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(filepath.Join(s.RunDir(id), LogFile))
	if err != nil || string(b) != "up\nsuite\n" {
		t.Errorf("log: %q, %v", b, err)
	}
	for _, bad := range []string{"", "..", "lower", "ABCDEFGHIJKLMNO1"} {
		if f, err := s.OpenLog(bad); !errors.Is(err, ErrInvalid) {
			if f != nil {
				_ = f.Close()
			}
			t.Errorf("OpenLog(%q): %v, want invalid", bad, err)
		}
	}
	if got := runsLeft(t, s); !slices.Equal(got, []string{id}) {
		t.Errorf("runs/ holds %q, want %s alone", got, id)
	}
}
