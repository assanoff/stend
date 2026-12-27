package hurl

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	hurlcore "github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/plugins/hurl/templates"
)

// newProject makes a project with suite 01.s of files 01.a.hurl and 02.b.hurl
// under root and returns their absolute paths.
func newProject(t *testing.T, root string) (string, string) {
	t.Helper()
	dir := filepath.Join(root, "tests", "01.s")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	a, b := filepath.Join(dir, "01.a.hurl"), filepath.Join(dir, "02.b.hurl")
	for _, f := range []string{a, b} {
		if err := os.WriteFile(f, []byte("GET http://localhost/\nHTTP 200\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return a, b
}

// postProgress posts p to /api/hurl/progress and returns the status.
func postProgress(t *testing.T, m *module, body string) int {
	t.Helper()
	rec := httptest.NewRecorder()
	m.progress(rec, httptest.NewRequest("POST", "/api/hurl/progress", strings.NewReader(body)))
	return rec.Code
}

// progressJSON is p as JSON.
func progressJSON(t *testing.T, p hurlcore.Progress) string {
	t.Helper()
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestProgressRunOnHost: a run of `stend suite` on the host reaches the pages: its
// paths, relative to the project, are the files of the service the stend knows
// under its own directory and name (the project is mounted into the container).
func TestProgressRunOnHost(t *testing.T) {
	root := t.TempDir()
	a, b := newProject(t, root)
	m := newModule(root, "")
	ch, _, cancel := m.live.subscribe(m.navServices())
	defer cancel()
	steps := []hurlcore.Progress{
		{Run: "r1", Type: hurlcore.ProgressStart, Service: "orders-api",
			Files: []string{"tests/01.s/01.a.hurl", "tests/01.s/02.b.hurl"}, Total: 2},
		{Run: "r1", Type: hurlcore.ProgressRunning, Service: "orders-api", File: "tests/01.s/01.a.hurl"},
		{Run: "r1", Type: hurlcore.ProgressDone, Service: "orders-api", File: "tests/01.s/01.a.hurl",
			Result: &passed},
		{Run: "r1", Type: hurlcore.ProgressEnd, Service: "orders-api", Aborted: true},
	}
	var msgs []string
	for _, p := range steps {
		if code := postProgress(t, m, progressJSON(t, p)); code != http.StatusNoContent {
			t.Fatalf("POST %s: status %d, want 204", p.Type, code)
		}
		msgs = append(msgs, next(t, ch))
	}
	if len(msgs) != len(steps) {
		t.Fatalf("got %d messages, want %d", len(msgs), len(steps))
	}
	service := filepath.Base(root)

	assertHas(t, "start", status(t, msgs[0], service), "0/2")
	assertHas(t, "start of b", slot(t, msgs[0], b), "is-queued")
	assertHas(t, "running", slot(t, msgs[1], a), "is-running")
	assertHas(t, "done", slot(t, msgs[2], a), "is-ok", "65/65")
	assertHas(t, "end", status(t, msgs[3], service), "aborted 1/2")
}

// TestProgressRejects: a step the stend cannot place is refused, and nothing
// reaches the pages.
func TestProgressRejects(t *testing.T) {
	root := t.TempDir()
	newProject(t, root)
	start := func(files ...string) string {
		return progressJSON(t, hurlcore.Progress{Run: "r1", Type: hurlcore.ProgressStart, Files: files, Total: 1})
	}
	tests := []struct {
		name string
		body string
		want int
	}{
		{name: "not JSON", body: "{", want: http.StatusBadRequest},
		{name: "no run", body: `{"type":"start"}`, want: http.StatusBadRequest},
		{name: "unknown step", body: `{"run":"r1","type":"pause"}`, want: http.StatusBadRequest},
		{name: "file out of the tests", body: start("tests/../../etc/x.hurl"), want: http.StatusBadRequest},
		{name: "not a hurl file", body: start("tests/01.s/vars.env"), want: http.StatusBadRequest},
		{name: "absolute path", body: start("/etc/x.hurl"), want: http.StatusBadRequest},
		{
			name: "done without its result",
			body: progressJSON(t, hurlcore.Progress{Run: "r1", Type: hurlcore.ProgressDone, File: "tests/01.s/01.a.hurl"}),
			want: http.StatusBadRequest,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newModule(root, "")
			ch, _, cancel := m.live.subscribe(m.navServices())
			defer cancel()

			if got := postProgress(t, m, tt.body); got != tt.want {
				t.Errorf("status %d, want %d", got, tt.want)
			}
			if len(ch) != 0 {
				t.Errorf("a refused step reaches the pages: %s", <-ch)
			}
		})
	}
}

// TestProgressUnknownService: in a workspace of several services a run of a
// service the stend does not have is refused.
func TestProgressUnknownService(t *testing.T) {
	root := t.TempDir()
	newProject(t, filepath.Join(root, "orders"))
	newProject(t, filepath.Join(root, "billing"))
	m := newModule(root, "")
	body := progressJSON(t, hurlcore.Progress{Run: "r1", Type: hurlcore.ProgressStart, Service: "payments",
		Files: []string{"tests/01.s/01.a.hurl"}, Total: 1})

	if got := postProgress(t, m, body); got != http.StatusNotFound {
		t.Errorf("status %d, want 404", got)
	}
	body = strings.Replace(body, "payments", "billing", 1)
	if got := postProgress(t, m, body); got != http.StatusNoContent {
		t.Errorf("run of billing: status %d, want 204", got)
	}
}

// readEvent reads one SSE event from r and returns its data, the data: lines
// joined by \n as EventSource and htmx join them.
func readEvent(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	var data []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read event: %v (so far %q)", err, data)
		}
		line = strings.TrimRight(line, "\n")
		switch {
		case line == "" && data != nil:
			return strings.Join(data, "\n")
		case strings.HasPrefix(line, "data: "):
			data = append(data, strings.TrimPrefix(line, "data: "))
		case strings.HasPrefix(line, "event:"):
			t.Fatalf("named event %q: htmx swaps only unnamed messages", line)
		}
	}
}

// TestLiveStream: a page gets the state of its navigation first, then every
// change, as unnamed SSE messages htmx swaps; the stream ends when the stend
// closes the progress, so a stopping server does not wait on it.
func TestLiveStream(t *testing.T) {
	root := t.TempDir()
	a, b := newProject(t, root)
	m := newModule(root, "")
	srv := httptest.NewServer(http.HandlerFunc(m.liveStream))
	defer srv.Close()

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}
	r := bufio.NewReader(resp.Body)

	snap := readEvent(t, r)
	assertHas(t, "state of a", snap, `id="`+templates.ResultID(a)+`"`)
	assertHas(t, "state of b", snap, `id="`+templates.ResultID(b)+`"`)
	assertHas(t, "state of the service", snap, `id="`+templates.LiveID(filepath.Base(root))+`"`)

	m.live.start(filepath.Base(root), "r1", []string{a}, 1)
	assertHas(t, "start", slot(t, readEvent(t, r)+"\n", a), "is-queued")

	m.live.close()
	rest, err := io.ReadAll(r)
	if err != nil || bytes.Contains(rest, []byte("<")) {
		t.Errorf("the stream goes on after the close: %q, %v", rest, err)
	}
}

// TestNavFollowsLiveProgress: the navigation follows the live progress
// (hx-sse:connect), and every element its state swaps out of band is in the
// navigation (the status of every suite and service, the count of the runs
// left) or in the panel of its suite (its status, the result slot of every file).
func TestNavFollowsLiveProgress(t *testing.T) {
	root := t.TempDir()
	newProject(t, root)
	m := newModule(root, "")
	rec := httptest.NewRecorder()
	m.navFragment(rec, httptest.NewRequest("GET", "/api/hurl/nav", nil))
	page := rec.Body.String()
	rec = httptest.NewRecorder()
	m.suiteView(rec, httptest.NewRequest("GET", "/api/hurl/suite?suite=01.s", nil))
	panel := rec.Body.String()
	_, state, cancel := m.live.subscribe(m.navServices())
	cancel()

	assertHas(t, "navigation", page, `hx-sse:connect="/api/hurl/live"`)
	targets := regexp.MustCompile(`id="([^"]+)"[^>]*hx-swap-oob`).FindAllStringSubmatch(state, -1)
	if len(targets) != 6 {
		t.Fatalf("state swaps %d elements, want 6 (2 files, a suite in the navigation and "+
			"in its panel, 1 service, the runs left): %s", len(targets), state)
	}
	for _, id := range targets {
		if strings.Count(page+panel, `id="`+id[1]+`"`) != 1 {
			t.Errorf("navigation and suite panel have no single element %q the live state swaps", id[1])
		}
	}
	if strings.Contains(page+panel, "hx-swap-oob") {
		t.Error("navigation or suite panel renders an out-of-band swap")
	}
}
