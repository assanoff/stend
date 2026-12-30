package hurl

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDiscoverWorkspace_MultiService(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "svc-b", "tests", "01.foo", "01.a.hurl"), "")
	writeFile(t, filepath.Join(root, "svc-a", "tests", "01.bar", "01.b.hurl"), "")
	// a directory without tests/ is not a service
	writeFile(t, filepath.Join(root, "docs", "README.md"), "")
	// a directory with an empty tests/ (no *.hurl) is not a service
	writeFile(t, filepath.Join(root, "svc-empty", "tests", ".keep"), "")

	ws, err := DiscoverWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(ws.Services) != 2 {
		t.Fatalf("want 2 services, got %d: %+v", len(ws.Services), ws.Services)
	}
	if ws.Services[0].Name != "svc-a" || ws.Services[1].Name != "svc-b" {
		t.Fatalf("services not sorted by name: %+v", ws.Services)
	}
	if s := ws.Service("svc-a"); s == nil || s.Collection == nil || len(s.Collection.Suites) != 1 {
		t.Fatalf("svc-a: wrong collection: %+v", s)
	}
	if ws.Service("nope") != nil {
		t.Errorf("a missing service must return nil")
	}
}

func TestDiscoverWorkspace_SingleBundleRoot(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "tests", "01.foo", "01.a.hurl"), "")

	ws, err := DiscoverWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(ws.Services) != 1 {
		t.Fatalf("want 1 service (root bundle), got %d: %+v", len(ws.Services), ws.Services)
	}
	if ws.Services[0].Dir != ws.Root {
		t.Errorf("a single service's Dir must equal Root: %q vs %q", ws.Services[0].Dir, ws.Root)
	}
}

// TestDiscoverWorkspace_Unreadable: a service whose tests cannot be read is in
// the workspace with the error; a directory whose content nobody may look at,
// such as the data of a database, is not a service.
func TestDiscoverWorkspace_Unreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every file")
	}
	root := t.TempDir()
	lock := func(path string) {
		t.Helper()
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o700) })
	}
	for _, name := range []string{"data", "ignore", "list", "locked", "ok"} {
		writeFile(t, filepath.Join(root, name, "tests", "01.a", "01.a.hurl"), "")
	}
	writeFile(t, filepath.Join(root, "ignore", "tests", ".suiteignore"), "01.a\n")
	writeFile(t, filepath.Join(root, "list", "tests", "suite.list"), "01.a\n")
	writeFile(t, filepath.Join(root, "file", "tests"), "not a directory")
	lock(filepath.Join(root, "data"))
	lock(filepath.Join(root, "ignore", "tests", ".suiteignore"))
	lock(filepath.Join(root, "list", "tests", "suite.list"))
	lock(filepath.Join(root, "locked", "tests"))

	ws, err := DiscoverWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range ws.Services {
		got = append(got, s.Name)
		if s.Collection == nil {
			t.Errorf("%s has no collection", s.Name)
		}
		broken := strings.Contains(s.Error, "permission denied")
		if want := s.Name != "ok"; broken != want || !want && s.Error != "" {
			t.Errorf("%s: error %q", s.Name, s.Error)
		}
	}
	if want := []string{"ignore", "list", "locked", "ok"}; !slices.Equal(got, want) {
		t.Errorf("services %q, want %q", got, want)
	}

	alone, err := DiscoverWorkspace(filepath.Join(root, "locked"))
	if err != nil || len(alone.Services) != 1 || alone.Services[0].Error == "" {
		t.Errorf("the project alone: %+v, %v; want it with its error", alone, err)
	}
}
