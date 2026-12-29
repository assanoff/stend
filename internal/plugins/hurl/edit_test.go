package hurl

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestPromptAnswer(t *testing.T) {
	tests := []struct {
		name, header, want string
	}{
		{name: "plain", header: "10.my-suite", want: "10.my-suite"},
		{name: "uri encoded by htmx 4", header: "01.my%20test", want: "01.my test"},
		{name: "trimmed", header: "%20a.hurl%20", want: "a.hurl"},
		{name: "bad escape kept as is", header: "100%", want: "100%"},
		{name: "missing", header: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/api/hurl/suite", nil)
			if tt.header != "" {
				r.Header.Set("HX-Prompt", tt.header)
			}
			if got := promptAnswer(r); got != tt.want {
				t.Errorf("promptAnswer(%q) = %q, want %q", tt.header, got, tt.want)
			}
		})
	}
}

// TestSaveOverNewerFile: neither editor writes over a file that was changed after
// its page was made: both answer 409, and the file stays. Opened again it is
// saved, and the editor of the file can go on saving.
func TestSaveOverNewerFile(t *testing.T) {
	if _, err := exec.LookPath("hurlfmt"); err != nil {
		t.Skip("no hurlfmt binary")
	}
	const (
		one   = "# Step 1: one\nGET http://localhost/one\nHTTP 200\n"
		two   = "# Step 2: two\nGET http://localhost/two\nHTTP 200\n"
		newer = "# Step 0: new\nGET http://localhost/new\nHTTP 200\n\n" + one + "\n" + two
	)
	hash := regexp.MustCompile(`data-hash="([^"]+)"`)
	for name, tt := range map[string]struct {
		page, route string
		content     string
	}{
		"file": {"/api/hurl/edit", "/api/hurl/save", one},
		"step": {"/api/hurl/file", "/api/hurl/step", two},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "tests", "01.s", "01.a.hurl")
			write := func(text string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			mux := http.NewServeMux()
			New(root, "").Install(func(p string, h http.Handler) { mux.Handle(p, h) })
			serve := func(r *http.Request) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, r)
				return w
			}
			open := func() string {
				t.Helper()
				w := serve(httptest.NewRequest(http.MethodGet, tt.page+"?path="+path, nil))
				m := hash.FindStringSubmatch(w.Body.String())
				if m == nil {
					t.Fatalf("the page names no text: %d %s", w.Code, w.Body)
				}
				return m[1]
			}
			save := func(hash string) *httptest.ResponseRecorder {
				t.Helper()
				body, err := json.Marshal(map[string]any{"service": filepath.Base(root),
					"path": path, "index": 1, "content": tt.content, "hash": hash})
				if err != nil {
					t.Fatal(err)
				}
				return serve(httptest.NewRequest(http.MethodPost, tt.route,
					strings.NewReader(string(body))))
			}

			write(one + "\n" + two)
			opened := open()
			write(newer)
			if w := save(opened); w.Code != http.StatusConflict {
				t.Errorf("save over a newer file: %d %s, want 409", w.Code, w.Body)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != newer {
				t.Errorf("the file is\n%s\n%v, want it untouched", got, err)
			}
			w := save(open())
			if w.Code != http.StatusOK {
				t.Fatalf("save of the file opened again: %d %s", w.Code, w.Body)
			}
			if name != "file" {
				return
			}
			var answer struct {
				Hash string `json:"hash"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
				t.Fatal(err)
			}
			if w := save(answer.Hash); w.Code != http.StatusOK || answer.Hash == "" {
				t.Errorf("the next save with hash %q: %d %s", answer.Hash, w.Code, w.Body)
			}
		})
	}
}

// A valid text that hurlfmt would write in another way passes the check and is
// saved as it is; one with an error of syntax is refused with the reason.
func TestCheckIsAboutSyntax(t *testing.T) {
	if _, err := exec.LookPath("hurlfmt"); err != nil {
		t.Skip("no hurlfmt binary")
	}
	tests := []struct {
		name, content string
		valid         bool
	}{
		{"formatted", "GET http://localhost/a\nHTTP 200\n", true},
		{"spaces", "GET   http://localhost/a\nHTTP    200\n", true},
		{"syntax error", "GET http://localhost/a\nHTTP 200\n[Asserts]\nstatus ===\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "tests", "01.s", "01.a.hurl")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			// A directory is a service when it has a test.
			other := filepath.Join(filepath.Dir(path), "02.b.hurl")
			if err := os.WriteFile(other, []byte("GET http://localhost/b\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			mux := http.NewServeMux()
			New(root, "").Install(func(p string, h http.Handler) { mux.Handle(p, h) })
			post := func(route string) (int, string, bool) {
				t.Helper()
				body, err := json.Marshal(map[string]any{"service": filepath.Base(root),
					"path": path, "content": tt.content})
				if err != nil {
					t.Fatal(err)
				}
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, route,
					strings.NewReader(string(body))))
				var answer struct {
					OK   bool   `json:"ok"`
					Diag string `json:"diag"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
					t.Fatalf("%s: %v in %s", route, err, w.Body)
				}
				return w.Code, answer.Diag, answer.OK
			}

			if _, diag, ok := post("/api/hurl/check"); ok != tt.valid || (diag == "") != tt.valid {
				t.Errorf("check: ok %v, diag %q, want ok %v", ok, diag, tt.valid)
			}
			code, diag, ok := post("/api/hurl/save")
			got, err := os.ReadFile(path)
			if !tt.valid {
				if code != http.StatusUnprocessableEntity || diag == "" || !os.IsNotExist(err) {
					t.Errorf("save: %d, diag %q, file %q, want a refusal", code, diag, got)
				}
				return
			}
			if code != http.StatusOK || !ok || err != nil || string(got) != tt.content {
				t.Errorf("save: %d, diag %q, file %q, %v, want the text as it is", code, diag, got, err)
			}
		})
	}
}
