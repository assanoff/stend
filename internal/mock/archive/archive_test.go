package archive

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/mock"
)

func stub(path string) *mock.Stub {
	st := &mock.Stub{
		Expect: mock.Expect{Method: mock.Equal("GET"), Path: mock.Equal(path)},
		Reply:  &mock.Reply{Status: 200},
	}
	_ = st.Prepare()
	return st
}

func TestRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions")
	a := New(dir)
	store := mock.NewStore(nil, 0, a)
	sid := store.CurrentID()
	if _, err := store.Add(sid, stub("/old"), stub("/new")); err != nil {
		t.Fatal(err)
	}
	_ = store.Append(sid, &mock.Record{Request: mock.Incoming{Path: "/new"}})
	store.Open("second")
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(dir, sid, "mocks.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if i, j := strings.Index(string(data), "/old"), strings.Index(string(data), "/new"); i > j {
		t.Fatalf("the file lists stubs oldest first:\n%s", data)
	}

	sessions, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 || sessions[1].Name != "second" {
		t.Fatalf("got %+v", sessions)
	}
	first := sessions[0]
	if len(first.Mocks) != 2 || first.Mocks[0].Expect.Path.Arg != "/new" ||
		len(first.History) != 1 {
		t.Fatalf("stubs come back newest first with the history: %+v", first)
	}
	if first.Mocks[0].Meta == nil || first.Mocks[0].Meta.ID == "" {
		t.Fatal("state is archived")
	}
}

func TestResetRewritesDirectory(t *testing.T) {
	dir := t.TempDir()
	a := New(dir)
	store := mock.NewStore(nil, 0, a)
	old := store.CurrentID()
	store.Reset(true)
	store.CurrentID()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, old)); !os.IsNotExist(err) {
		t.Fatalf("the dropped session directory is removed: %v", err)
	}
	sessions, err := Load(dir)
	if err != nil || len(sessions) != 1 || sessions[0].ID == old {
		t.Fatalf("got %+v %v", sessions, err)
	}
}

func TestLoadFailures(t *testing.T) {
	if s, err := Load(""); s != nil || err != nil {
		t.Fatal("no directory, no archive")
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("a missing directory is reported")
	}
	dir := t.TempDir()
	index := "- id: abc\n  name: x\n  date: 2026-01-01T00:00:00Z\n"
	if err := os.WriteFile(filepath.Join(dir, indexFile), []byte(index), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("a session without its files fails the load")
	}
}

// TestLoadNullSession: a null entry of the index is skipped.
func TestLoadNullSession(t *testing.T) {
	dir := t.TempDir()
	index := []byte("- null\n")
	if err := os.WriteFile(filepath.Join(dir, indexFile), index, 0o644); err != nil {
		t.Fatal(err)
	}
	sessions, err := Load(dir)
	if len(sessions) != 0 || err != nil {
		t.Fatalf("got %+v %v, want no session and no error", sessions, err)
	}
}

func TestClosedArchiveDropsUpdates(t *testing.T) {
	a := New(t.TempDir())
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	a.Stubs("x", nil) // must not panic or block
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
}
