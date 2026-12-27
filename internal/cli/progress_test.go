package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/assanoff/stend/internal/hurl"
)

// stend is a stend that records the progress posted to it and answers status
// to it; /api/querier answers querier.
type stend struct {
	*httptest.Server
	mu    sync.Mutex
	steps []hurl.Progress
}

func newStend(t *testing.T, status, querier int) *stend {
	t.Helper()
	s := &stend{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/hurl/progress":
			var p hurl.Progress
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				t.Errorf("progress body: %v", err)
			}
			s.mu.Lock()
			s.steps = append(s.steps, p)
			s.mu.Unlock()
			w.WriteHeader(status)
		case "/api/querier":
			w.WriteHeader(querier)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// posted returns the progress posted so far.
func (s *stend) posted() []hurl.Progress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]hurl.Progress(nil), s.steps...)
}

// TestReporterRun: the reporter posts the steps of a run, its paths relative to
// the project and the project directory as the service, all under one run id.
func TestReporterRun(t *testing.T) {
	s := newStend(t, http.StatusNoContent, http.StatusOK)
	var warn strings.Builder
	root := "/home/u/e2e/orders-api"
	a, b := root+"/tests/01.s/01.a.hurl", root+"/tests/01.s/02.b.hurl"
	ok := hurl.Outcome{OK: true, TimeMS: 13, AssertsOK: 65, AssertsTotal: 65, Requests: 5, Counted: true}

	r := newReporter(s.URL, root, nil, &warn)
	r.start(t.Context(), []string{a, b}, 4)
	r.running(t.Context(), a)
	r.done(t.Context(), a, "", ok)
	r.end(t.Context(), true)

	got := s.posted()
	want := []hurl.Progress{
		{Type: hurl.ProgressStart, Files: []string{"tests/01.s/01.a.hurl", "tests/01.s/02.b.hurl"}, Total: 4},
		{Type: hurl.ProgressRunning, File: "tests/01.s/01.a.hurl"},
		{Type: hurl.ProgressDone, File: "tests/01.s/01.a.hurl", Result: &ok},
		{Type: hurl.ProgressEnd, Aborted: true},
	}
	if len(got) != len(want) {
		t.Fatalf("posted %d steps, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		want[i].Run, want[i].Service = got[0].Run, "orders-api"
		if !progressEqual(got[i], want[i]) {
			t.Errorf("step %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if got[0].Run == "" {
		t.Error("the run has no id")
	}
	if warn.Len() != 0 {
		t.Errorf("warnings for a stend that takes the run: %q", warn.String())
	}
}

// progressEqual reports whether a and b are the same step.
func progressEqual(a, b hurl.Progress) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}

// TestReporterStendAway: a stend that is down gets one warning, one that has
// nowhere to show the run one note that does not blame the service, and both
// no more posts; the run goes on without it.
func TestReporterStendAway(t *testing.T) {
	old := newStend(t, http.StatusNotFound, http.StatusOK)
	broken := newStend(t, http.StatusInternalServerError, http.StatusOK)
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	tests := []struct {
		name string
		base string
		want string // the start of the only line
	}{
		{name: "stend without the tests", base: old.URL, want: "[INFO] the " +
			"stend UI does not show this run live: that stend has no copy of " +
			"the tests of p, or is too old\n"},
		{name: "stend that fails", base: broken.URL, want: "[WARN] the stend " +
			"UI will not show this run live: POST "},
		{name: "stend down", base: down.URL, want: "[WARN] the stend UI " +
			"will not show this run live: "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var warn strings.Builder
			r := newReporter(tt.base, "/p", nil, &warn)

			r.start(t.Context(), []string{"/p/tests/01.s/01.a.hurl"}, 1)
			r.running(t.Context(), "/p/tests/01.s/01.a.hurl")
			r.end(t.Context(), false)

			if got := warn.String(); !strings.HasPrefix(got, tt.want) ||
				strings.Count(got, "\n") != 1 {
				t.Errorf("printed %q, want one line %q", got, tt.want)
			}
		})
	}
	if n := len(old.posted()); n != 1 {
		t.Errorf("the old stend got %d posts, want 1 (the first, then the reporter is off)", n)
	}
}

// writeProject writes files (path relative to root → content) under root.
func writeProject(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSuiteReportsProgress: `stend suite` posts its run to the stend as it goes:
// the files of every suite, each file running and done with its asserts counted
// from the report, and the end.
func TestSuiteReportsProgress(t *testing.T) {
	if _, err := exec.LookPath("hurl"); err != nil {
		t.Skip("no hurl binary")
	}
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer app.Close()
	s := newStend(t, http.StatusNoContent, http.StatusOK)
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		"tests/01.s/suite.conf": "before = none\n",
		"tests/01.s/vars.env":   "app=" + app.URL + "\n",
		"tests/01.s/01.a.hurl":  "GET {{app}}/\nHTTP 200\n[Asserts]\njsonpath \"$.ok\" == true\n",
		"tests/01.s/02.b.hurl":  "GET {{app}}/\nHTTP 500\n",
	})
	t.Chdir(root)

	err := (&suiteCommand{URL: s.URL,
		Report: true}).Execute(nil)

	if err == nil {
		t.Error("suite with a failed file: no error")
	}
	got := s.posted()
	types := make([]string, len(got))
	for i, p := range got {
		types[i] = string(p.Type) + " " + p.File
	}
	want := []string{
		"start ", "running tests/01.s/01.a.hurl", "done tests/01.s/01.a.hurl",
		"running tests/01.s/02.b.hurl", "done tests/01.s/02.b.hurl", "end ",
	}
	if strings.Join(types, "|") != strings.Join(want, "|") {
		t.Fatalf("posted %q, want %q", types, want)
	}
	if got[0].Total != 2 || len(got[0].Files) != 2 || got[0].Service != filepath.Base(root) {
		t.Errorf("start = %+v, want 2 files of %s", got[0], filepath.Base(root))
	}
	if a := got[2].Result; a == nil || !a.OK || !a.Counted || a.AssertsTotal == 0 {
		t.Errorf("done of a = %+v, want passed with its asserts counted", a)
	}
	if b := got[4].Result; b == nil || b.OK {
		t.Errorf("done of b = %+v, want failed", b)
	}
	if got[5].Aborted {
		t.Error("a finished run ends aborted")
	}
}

// TestSuiteAbortedProgress: a suite that stops on a failed reset ends its run
// aborted, so the page does not show it running forever.
func TestSuiteAbortedProgress(t *testing.T) {
	s := newStend(t, http.StatusNoContent, http.StatusInternalServerError)
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		"tests/01.s/suite.conf": "before = truncate:users\n",
		"tests/01.s/01.a.hurl":  "GET http://localhost:1/\nHTTP 200\n",
	})
	t.Chdir(root)

	err := (&suiteCommand{URL: s.URL}).Execute(nil)

	if err == nil {
		t.Fatal("suite with a failed reset: no error")
	}
	got := s.posted()
	if len(got) != 2 || got[0].Type != hurl.ProgressStart || got[1].Type != hurl.ProgressEnd || !got[1].Aborted {
		t.Errorf("posted %+v, want start, then an aborted end", got)
	}
}
