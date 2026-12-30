package hurl

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveConfigPath(t *testing.T) {
	m := &module{}
	dir := string(filepath.Separator) + "svc"

	ok := map[string]string{
		".env":                  "/svc/.env",
		".env.project":          "/svc/.env.project",
		"postgres.env":          "/svc/postgres.env",
		"tests/01.foo/vars.env": "/svc/tests/01.foo/vars.env",
	}
	for in, want := range ok {
		got, err := m.resolveConfigPath(dir, in)
		if err != nil || got != filepath.Clean(want) {
			t.Errorf("%q → %q, err=%v (want %q)", in, got, err, want)
		}
	}

	bad := []string{
		"../secret", "tests/../../etc/passwd", "/etc/passwd", "config.yml",
		"sub/.env", "tests/01.foo/other.txt", "tests/bad name/vars.env",
		"tests/a/b/vars.env", "",
	}
	for _, in := range bad {
		if _, err := m.resolveConfigPath(dir, in); err == nil {
			t.Errorf("%q must be rejected", in)
		}
	}
}

func TestWriteConfigFile_PreservesMode(t *testing.T) {
	dir := t.TempDir()

	// existing .env 0600 → permissions kept, content updated
	env := filepath.Join(dir, ".env")
	if err := os.WriteFile(env, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeConfigFile(env, "A=2\n"); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(env)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf(".env permissions not kept: %v", fi.Mode().Perm())
	}
	if b, _ := os.ReadFile(env); string(b) != "A=2\n" {
		t.Errorf("content: %q", b)
	}

	// new file (directory created too) → 0644
	nv := filepath.Join(dir, "tests", "01.x", "vars.env")
	if err := writeConfigFile(nv, "X=1"); err != nil {
		t.Fatal(err)
	}
	fi2, err := os.Stat(nv)
	if err != nil {
		t.Fatal(err)
	}
	if fi2.Mode().Perm() != 0o644 {
		t.Errorf("new file permissions: %v (want 0644)", fi2.Mode().Perm())
	}
}

// TestEditorsOfUnreadableFile: a file that is there and cannot be read is
// answered with the error, not with an empty form whose Save would erase it.
func TestEditorsOfUnreadableFile(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every file")
	}
	root := t.TempDir()
	newProject(t, root)
	for _, name := range []string{".env", "tests/01.s/vars.env", "tests/01.s/doc.md"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("A=1\n"), 0o200); err != nil {
			t.Fatal(err)
		}
	}
	m := &module{workspaceRoot: root}
	for target, view := range map[string]http.HandlerFunc{
		"/api/hurl/config":                m.configList,
		"/api/hurl/config?file=.env":      m.configList,
		"/api/hurl/config?suite=01.s":     m.configList,
		"/api/hurl/doc?suite=01.s":        m.docView,
		"/api/hurl/doc?suite=01.s&edit=1": m.docView,
	} {
		t.Run(target, func(t *testing.T) {
			w := httptest.NewRecorder()
			view(w, httptest.NewRequest(http.MethodGet, target, nil))
			page := w.Body.String()
			if !strings.Contains(page, "permission denied") ||
				strings.Contains(page, "<textarea") || strings.Contains(page, "no doc.md yet") {
				t.Errorf("want the error and no form, got\n%s", page)
			}
		})
	}
}

// TestUnreadableTests: the page says which service has tests that cannot be
// read, and a run of all of them is refused: some would be left out.
func TestUnreadableTests(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every file")
	}
	root := t.TempDir()
	newProject(t, root)
	ignore := filepath.Join(root, "tests", ".suiteignore")
	if err := os.WriteFile(ignore, []byte("02.wip\n"), 0o200); err != nil {
		t.Fatal(err)
	}
	m := &module{workspaceRoot: root, live: newLive()}

	w := httptest.NewRecorder()
	m.navFragment(w, httptest.NewRequest(http.MethodGet, "/api/hurl/nav", nil))
	if !strings.Contains(w.Body.String(), "permission denied") {
		t.Errorf("no error in the navigation:\n%s", w.Body)
	}
	_, err := m.resolveRun(httptest.NewRequest(http.MethodGet, "/api/hurl/events?suite=all", nil))
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("run of all suites: %v, want the error of .suiteignore", err)
	}
}
