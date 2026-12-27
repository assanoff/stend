package scenario

import (
	"net/http"
	"net/http/httptest"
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
