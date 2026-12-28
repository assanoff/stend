package scenario

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The list says why it is empty when the workspace cannot be read.
func TestListPage_NoWorkspace(t *testing.T) {
	m := newModule(filepath.Join(t.TempDir(), "none"))
	w := httptest.NewRecorder()

	m.listPage(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"/api/scenario", http.NoBody))

	got := w.Body.String()
	if !strings.Contains(got, "alert-error") || !strings.Contains(got, "no such file") {
		t.Errorf("page = %s\nwant the error of the workspace", got)
	}
}

// remove takes the step of ?i= out of the form, and none when i is no number.
func TestMutateRemove(t *testing.T) {
	const form = "s0_kind=hurl&s0_name=first&s1_kind=hurl&s1_name=second"
	tests := []struct {
		i             string
		first, second bool // the steps that stay
	}{
		{"0", false, true},
		{"1", true, false},
		{"2", true, true},
		{"x", true, true},
	}
	m := newModule(t.TempDir())
	for _, tt := range tests {
		t.Run(tt.i, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
				"/api/scenario/mutate?op=remove&i="+tt.i, strings.NewReader(form))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")

			m.mutate(w, r)

			got := w.Body.String()
			if strings.Contains(got, `value="first"`) != tt.first ||
				strings.Contains(got, `value="second"`) != tt.second {
				t.Errorf("form = %s\nwant first %v, second %v", got, tt.first, tt.second)
			}
		})
	}
}

// A ref that is not a test of the service is refused by the preview, the save
// and the run: nothing of the file is shown and no scenario is written.
func TestRefOutsideTests(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "orders")
	if err := os.MkdirAll(filepath.Join(dir, "tests", "01.a"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"orders/tests/01.a/01.get.hurl": "GET http://localhost/ok\n",
		"secret.hurl":                   "TOP-SECRET",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := newModule(root)
	post := func(h http.HandlerFunc, ref string) *httptest.ResponseRecorder {
		form := url.Values{"service": {"orders"}, "name": {"x"},
			"s0_kind": {"ref"}, "s0_ref": {ref}}
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/",
			strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	for name, h := range map[string]http.HandlerFunc{
		"preview": m.preview, "save": m.save, "run": m.run,
	} {
		w := post(h, "../secret.hurl")
		if w.Code != http.StatusBadRequest ||
			!strings.Contains(w.Body.String(), "inside tests/") ||
			strings.Contains(w.Body.String(), "TOP-SECRET") {
			t.Errorf("%s: %d %s, want 400 and what a ref is", name, w.Code, w.Body)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "scenarios")); !os.IsNotExist(err) {
		t.Errorf("a refused scenario left scenarios/: %v", err)
	}
	w := post(m.preview, "tests/01.a/01.get.hurl")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "localhost/ok") {
		t.Errorf("preview of a test: %d %s", w.Code, w.Body)
	}
}

// newBundle returns the module of a project with one service, orders, and the
// path of its bundle flow, which holds text.
func newBundle(t *testing.T, text string) (*module, string) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "orders", "scenarios", "flow.scenario.yaml")
	for _, dir := range []string{filepath.Dir(path),
		filepath.Join(root, "orders", "tests", "01.a")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	test := filepath.Join(root, "orders", "tests", "01.a", "01.get.hurl")
	for name, text := range map[string]string{path: text, test: "GET http://a/\n"} {
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return newModule(root), path
}

func postForm(t *testing.T, h http.HandlerFunc, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/",
		strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

// TestEditPage_BrokenFile: a file that cannot be read as a bundle opens as its
// error, not as an empty form that a save would write over it.
func TestEditPage_BrokenFile(t *testing.T) {
	m, path := newBundle(t, "name: flow\nsteps:\n  - name: a\n   hurl: GET http://a/\n")
	w := httptest.NewRecorder()
	m.editPage(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"/api/scenario/edit?service=orders&path="+url.QueryEscape(path), http.NoBody))
	got := w.Body.String()
	if !strings.Contains(got, "yaml: line") || strings.Contains(got, "<form") {
		t.Errorf("page = %s\nwant the error with its line and no form", got)
	}
}

// TestSaveNewBundle: a new bundle does not replace the one that has its name, and
// the form learns the file of a bundle it has saved.
func TestSaveNewBundle(t *testing.T) {
	const text = "name: flow # mine\nsteps: []\n"
	m, path := newBundle(t, text)
	form := func(name, path string) url.Values {
		return url.Values{"service": {"orders"}, "name": {name}, "path": {path},
			"s0_kind": {"hurl"}, "s0_hurl": {"GET http://a/"}}
	}
	for name, h := range map[string]http.HandlerFunc{"save": m.save, "run": m.run} {
		w := postForm(t, h, form("flow", ""))
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "taken") {
			t.Errorf("%s of a new flow: %d %s, want 409", name, w.Code, w.Body)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != text {
			t.Errorf("%s: the file is %q, %v, want it untouched", name, got, err)
		}

		created := filepath.Join(filepath.Dir(path), name+".scenario.yaml")
		w = postForm(t, h, form(name, ""))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(),
			`id="sc-path" name="path" value="`+created+`"`) {
			t.Errorf("%s of a new name: %d %s, want its path for the form",
				name, w.Code, w.Body)
		}
		if w := postForm(t, h, form(name, created)); w.Code != http.StatusOK {
			t.Errorf("%s again: %d %s", name, w.Code, w.Body)
		}
	}
	fi, err := os.Stat(filepath.Join(filepath.Dir(path), "save.scenario.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o644 {
		t.Errorf("a saved file has mode %v, want 0644", got)
	}
}
