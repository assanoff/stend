package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// secret is what the files outside the directory of a run hold.
const secret = "the content of a file outside the run"

// redirect is any status of a redirect in the tests of the files.
const redirect = 3

// TestRunFiles: the report, the coverage report and the log of a run are
// served from its directory, each as the type it is and never sniffed;
// nothing outside the directory is, through .. or a symbolic link, nor
// the files of an id that is not one.
func TestRunFiles(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	const id = "ABCDEFGHIJKLM234"
	dir := s.store.RunDir(id)
	files := map[string]string{
		"report/index.html":           "<html>the report</html>",
		"report/store/report.json":    `{"ok":true}`,
		"coverage/index.html":         "<html>the coverage</html>",
		"coverage/coverage.out":       "mode: atomic\n",
		"log.txt":                     "<script>the log</script>\n",
		"other.txt":                   "not served",
		"../../secret.txt":            secret,
		"../abcdefghijklmnop/log.txt": secret,
	}
	for name, body := range files {
		writeFile(t, filepath.Join(dir, name), body)
	}
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "secret.txt"), secret)
	links := map[string]string{
		"report/leak.txt": "../../../secret.txt",
		"report/abs.txt":  filepath.Join(s.cfg.Home, "secret.txt"),
		"report/out":      outside,
		"report/log.txt":  "../log.txt", // inside: served
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		path   string
		status int
		ctype  string
		body   string
	}{
		{"/runs/" + id + "/report/", 200, "text/html; charset=utf-8",
			"the report"},
		{"/runs/" + id + "/report/store/report.json", 200,
			"application/json", `{"ok":true}`},
		{"/runs/" + id + "/coverage/", 200, "text/html; charset=utf-8",
			"the coverage"},
		{"/runs/" + id + "/coverage/coverage.out", 200, "", "mode: atomic"},
		{"/runs/" + id + "/log.txt", 200, "text/plain; charset=utf-8",
			"<script>the log</script>"},
		{"/runs/" + id + "/report/log.txt", 200, "", "the log"},
		{"/runs/" + id + "/report/index.html", redirect, "", ""},
		{"/runs/" + id + "/report", redirect, "", ""},
		{"/runs/" + id + "/report/nope.html", 404, "", ""},
		{"/runs/" + id + "/other.txt", 404, "", ""},
		{"/runs/" + id + "/", 404, "", ""},
		{"/runs/QRSTUVWXYZ234567/log.txt", 404, "", ""},
		// links out of the run's directory
		{"/runs/" + id + "/report/leak.txt", 404, "", ""},
		{"/runs/" + id + "/report/abs.txt", 404, "", ""},
		{"/runs/" + id + "/report/out/secret.txt", 404, "", ""},
		// ids that are not ids
		{"/runs/abcdefghijklmnop/log.txt", 404, "", ""},
		{"/runs/ABCDEFGHIJKLM23/log.txt", 404, "", ""},
		{"/runs/ABCDEFGHIJKLM2345/log.txt", 404, "", ""},
		{"/runs/ABCDEFGHIJKLM231/log.txt", 404, "", ""},
	}
	for _, tt := range tests {
		a := call(s, "GET", tt.path, "")
		status := a.status
		if status/100 == 3 {
			status = redirect
		}
		if status != tt.status || !strings.Contains(a.body, tt.body) {
			t.Errorf("GET %s: %d %q, want %d with %q", tt.path, a.status,
				a.body, tt.status, tt.body)
		}
		if strings.Contains(a.body, secret) {
			t.Errorf("GET %s: a secret: %q", tt.path, a.body)
		}
		if tt.ctype != "" && a.header.Get("Content-Type") != tt.ctype {
			t.Errorf("GET %s: Content-Type %q, want %q", tt.path,
				a.header.Get("Content-Type"), tt.ctype)
		}
		if a.status == 200 &&
			(a.header.Get("X-Content-Type-Options") != "nosniff" ||
				a.header.Get("Content-Security-Policy") !=
					"sandbox allow-scripts") {
			t.Errorf("GET %s: X-Content-Type-Options %q, "+
				"Content-Security-Policy %q; want nosniff and a sandbox",
				tt.path, a.header.Get("X-Content-Type-Options"),
				a.header.Get("Content-Security-Policy"))
		}
	}

	// .. never leaves the directory: the path is cleaned first, and the
	// cleaned one is not a file of the run.
	for _, p := range []string{
		"/runs/" + id + "/report/../../secret.txt",
		"/runs/" + id + "/report/../../../secret.txt",
		"/runs/" + id + "/report/%2e%2e/%2e%2e/%2e%2e/secret.txt",
		"/runs/" + id + "/report/..%2f..%2f..%2fsecret.txt",
		"/runs/../secret.txt",
	} {
		a := call(s, "GET", p, "")
		if a.status == 200 || strings.Contains(a.body, secret) {
			t.Errorf("GET %s: %d %q", p, a.status, a.body)
		}
		if loc := a.header.Get("Location"); a.status/100 == 3 {
			b := call(s, "GET", loc, "")
			if b.status != 404 || strings.Contains(b.body, secret) {
				t.Errorf("GET %s, then %s: %d %q", p, loc, b.status, b.body)
			}
		}
	}
}

// TestRunFS: the root refuses a link out of the directory with an error of
// its own; runFS makes it, as any error but a permission's, not found.
func TestRunFS(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "run", "a.txt"), "a")
	writeFile(t, filepath.Join(dir, "secret.txt"), secret)
	err := os.Symlink("../secret.txt", filepath.Join(dir, "run", "leak.txt"))
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(filepath.Join(dir, "run"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	fsys := runFS{root.FS()}
	if f, err := fsys.Open("a.txt"); err != nil {
		t.Errorf("a.txt: %v", err)
	} else {
		_ = f.Close()
	}
	for _, name := range []string{"leak.txt", "nope.txt", "../secret.txt"} {
		f, err := fsys.Open(name)
		if !os.IsNotExist(err) {
			if f != nil {
				_ = f.Close()
			}
			t.Errorf("%s: %v, want not found", name, err)
		}
	}
}
