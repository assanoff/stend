package archive

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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

func TestCheckID(t *testing.T) {
	tests := []struct {
		id string
		ok bool
	}{
		{"V1StGXR8_", true}, // as the store makes them
		{"-_-_-_-_-", true},
		{"team 1.a", true},
		{"..a", true},
		{"\u0441\u0435\u0441\u0441\u0438\u044f", true},
		{"", false},
		{".", false},
		{"..", false},
		{"../..", false},
		{"a/../..", false},
		{"a/b", false},
		{"a/", false},
		{"/a", false},
		{`a\b`, false},
		{`..\a`, false},
		{"sessions.yml", false},
		{"Sessions.YML", false},
	}
	for _, tt := range tests {
		t.Run(tt.id, func(t *testing.T) {
			err := CheckID(tt.id)
			if (err == nil) != tt.ok {
				t.Fatalf("CheckID(%q) = %v, want ok %v", tt.id, err, tt.ok)
			}
			if err != nil && !strings.Contains(err.Error(), strconv.Quote(tt.id)) {
				t.Errorf("CheckID(%q) = %q, want the id in it", tt.id, err)
			}
		})
	}
}

// writeFiles writes files, by path in dir, with their directories.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// tree returns the regular files under dir, by path in it.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		rel, _ := filepath.Rel(dir, path) // path is under dir
		files[rel] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// session returns a session with the id and one mock.
func session(id string) *mock.Session {
	return &mock.Session{
		ID:    id,
		Name:  id,
		Mocks: []*mock.Stub{stub("/x")},
	}
}

// Whatever the ids and the links in its directory, the archive writes nothing
// outside of it; the sessions beside them are kept.
func TestWriteStaysInDirectory(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	project := map[string]string{
		"mocks.yml": "# of the project\n", "history.yml": "# of the project\n",
	}
	writeFiles(t, base, project)
	writeFiles(t, outside, project)
	want := tree(t, base)

	dir := filepath.Join(base, "data", "sessions")
	a := New(dir)
	// Two flushes, as an import empties the directory with its links.
	a.All([]*mock.Session{session("../.."), session(outside), session("ok")})
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "linked")); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	writeFiles(t, dir, map[string]string{"file/history.yml": "[]\n"})
	err := os.Symlink(filepath.Join(outside, stubsFile), filepath.Join(dir, "file", stubsFile))
	if err != nil {
		t.Fatal(err)
	}
	a = New(dir)
	a.Stubs("linked", []*mock.Stub{stub("/x")})
	a.Stubs("file", []*mock.Stub{stub("/x")})
	a.Stubs("ok", []*mock.Stub{stub("/kept")})
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}

	got := tree(t, base)
	if text := got["data/sessions/ok/mocks.yml"]; !strings.Contains(text, "/kept") {
		t.Errorf("mocks of the ordinary session = %q, want /kept in them", text)
	}
	maps.DeleteFunc(got, func(name, _ string) bool {
		return strings.HasPrefix(name, "data/sessions/")
	})
	if !maps.Equal(got, want) {
		t.Errorf("files outside the archive = %v\nwant %v", got, want)
	}

	// Emptying the directory removes the links, not what they lead to.
	a = New(dir)
	a.All([]*mock.Session{session("new")})
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if got := tree(t, outside); !maps.Equal(got, project) {
		t.Errorf("files behind the links = %v\nwant %v", got, project)
	}
}

// Load reads nothing outside the directory: an id that leads there is left out
// and named, the ordinary sessions of the index are loaded.
func TestLoadLeavesOutRefusedIDs(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "data", "sessions")
	mocks := "- request: {method: GET, path: /x}\n  response: {status: 200}\n"
	writeFiles(t, base, map[string]string{"mocks.yml": mocks, "history.yml": "[]\n"})
	writeFiles(t, dir, map[string]string{
		indexFile:               "- id: V1StGXR8_\n- id: ../..\n- id: ''\n- id: team 1.a\n",
		"V1StGXR8_/mocks.yml":   mocks,
		"V1StGXR8_/history.yml": "[]\n",
		"team 1.a/mocks.yml":    mocks,
		"team 1.a/history.yml":  "[]\n",
		"mocks.yml":             mocks, // where an empty id leads
		"history.yml":           "[]\n",
	})

	sessions, err := Load(dir)

	var ids []string
	for _, s := range sessions {
		ids = append(ids, s.ID)
		if len(s.Mocks) != 1 {
			t.Errorf("session %q has %d mocks, want 1", s.ID, len(s.Mocks))
		}
	}
	if want := []string{"V1StGXR8_", "team 1.a"}; !slices.Equal(ids, want) {
		t.Errorf("sessions = %q, want %q", ids, want)
	}
	if err == nil || !strings.Contains(err.Error(), `"../.."`) {
		t.Errorf("error = %v, want the refused id in it", err)
	}
}

// A session directory that is a link leading out is not read.
func TestLoadDoesNotFollowLinkOut(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "sessions")
	writeFiles(t, base, map[string]string{
		"outside/mocks.yml": "[]\n", "outside/history.yml": "[]\n",
		"sessions/sessions.yml": "- id: linked\n",
	})
	err := os.Symlink(filepath.Join(base, "outside"), filepath.Join(dir, "linked"))
	if err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if sessions, err := Load(dir); err == nil || len(sessions) != 0 {
		t.Errorf("got %+v %v, want no session and an error", sessions, err)
	}
}

// TestResetKeepsForeignFiles: a reset removes the sessions of the archive, not
// what somebody else keeps in the directory, in the one of a session too.
func TestResetKeepsForeignFiles(t *testing.T) {
	dir := t.TempDir()
	a := New(dir)
	store := mock.NewStore(nil, 0, a)
	old := store.CurrentID()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	foreign := []string{"mocks.yml", "sub/prices.binpb", old + "/notes.txt"}
	for _, name := range foreign {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("mine"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a = New(dir)
	store = mock.NewStore(nil, 0, a)
	store.Reset(true)
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range foreign {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(got) != "mine" {
			t.Errorf("%s = %q, %v, want it untouched", name, got, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, old, historyFile)); !os.IsNotExist(err) {
		t.Errorf("the history of the dropped session: %v, want it removed", err)
	}
}

// TestLoadBrokenSession: a session that cannot be read does not take the
// others with it, and a history that cannot be read does not take the mocks.
func TestLoadBrokenSession(t *testing.T) {
	const (
		mocks  = "- request: {method: GET, path: /x}\n  response: {status: 200}\n"
		broken = "- request:\n    body: |\n      \tname\n- {\n"
	)
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		indexFile:              "- id: good\n- id: no-history\n- id: no-mocks\n- id: last\n",
		"good/mocks.yml":       mocks,
		"good/history.yml":     "[]\n",
		"no-history/mocks.yml": mocks, "no-history/history.yml": broken,
		"no-mocks/mocks.yml": broken, "no-mocks/history.yml": "[]\n",
		"last/mocks.yml":   mocks,
		"last/history.yml": "[]\n",
	})

	sessions, err := Load(dir)

	var ids []string
	for _, s := range sessions {
		ids = append(ids, s.ID)
		if len(s.Mocks) != 1 || len(s.History) != 0 {
			t.Errorf("session %q has %d mocks and %d records, want 1 and 0",
				s.ID, len(s.Mocks), len(s.History))
		}
	}
	if want := []string{"good", "no-history", "last"}; !slices.Equal(ids, want) {
		t.Errorf("sessions = %q, want %q", ids, want)
	}
	for _, want := range []string{`the history of session "no-history"`,
		`leave out session "no-mocks"`} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want %s in it", err, want)
		}
	}
}
