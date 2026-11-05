package hurl

import (
	"path/filepath"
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
