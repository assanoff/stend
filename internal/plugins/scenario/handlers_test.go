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
