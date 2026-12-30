package hurl

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// messages splits an SSE stream into the data of its messages; a named event
// fails the test: htmx swaps only unnamed messages.
func messages(t *testing.T, stream string) []string {
	t.Helper()
	var out []string
	for block := range strings.SplitSeq(stream, "\n\n") {
		var data []string
		for line := range strings.SplitSeq(block, "\n") {
			switch {
			case strings.HasPrefix(line, "event:"):
				t.Fatalf("named event %q: htmx swaps only unnamed messages", line)
			case strings.HasPrefix(line, "data: "):
				data = append(data, strings.TrimPrefix(line, "data: "))
			}
		}
		if data != nil {
			out = append(out, strings.Join(data, "\n"))
		}
	}
	return out
}

// part returns the message that swaps html into the part of the run view, or "".
func part(msgs []string, name string) string {
	for _, m := range msgs {
		if strings.HasPrefix(m, `<div hx-swap-oob="innerHTML:find [data-sse-`+name+`]">`) {
			return m
		}
	}
	return ""
}

// newRunProject makes a project whose suite 01.s has a passing a and a failing b
// against app, and returns its root.
func newRunProject(t *testing.T, appURL string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "tests", "01.s")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"01.a.hurl":  "# a passes\nGET {{app}}/\nHTTP 200\n",
		"02.b.hurl":  "GET {{app}}/\nHTTP 500\n",
		"vars.env":   "app=" + appURL + "\n",
		"suite.conf": "before = none\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// okApp answers 200 to everything.
func okApp(t *testing.T) *httptest.Server {
	t.Helper()
	app := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(app.Close)
	return app
}

// TestRunViewStreams: the run view loads its stream with htmx (hx-get on load):
// the lines go to the log, the parts of the run to their places.
func TestRunViewStreams(t *testing.T) {
	m := newModule(newRunProject(t, "http://localhost:1"), "")
	rec := httptest.NewRecorder()

	m.runFragment(rec, httptest.NewRequest("GET", "/api/hurl/run?suite=01.s", nil))

	assertHas(t, "run view", rec.Body.String(),
		`hx-get="/api/hurl/events?service=&amp;suite=01.s"`, `hx-trigger="load"`,
		`hx-target="find [data-sse-log]"`, `hx-swap="beforeend scroll:bottom settle:0"`,
		"data-sse-log", "data-sse-summary", "data-sse-report", "data-sse-done")
}

// TestRunStream: a run streams its log line by line, then its summary, report
// link and details, as messages htmx swaps.
func TestRunStream(t *testing.T) {
	if _, err := exec.LookPath("hurl"); err != nil {
		t.Skip("no hurl binary")
	}
	m := newModule(newRunProject(t, okApp(t).URL), "")
	rec := httptest.NewRecorder()

	m.events(rec, httptest.NewRequest("GET", "/api/hurl/events?suite=01.s", nil))

	if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}
	msgs := messages(t, rec.Body.String())
	if len(msgs) < 2 || msgs[0] != "<div>reset before: none</div>" || msgs[1] != "<div>$ hurl --test 01.a.hurl</div>" {
		t.Fatalf("messages = %q, want the first lines of the log first", msgs)
	}
	assertHas(t, "summary", part(msgs, "summary"), "passed=1 failed=1")
	assertHas(t, "report", part(msgs, "report"), `href="/api/hurl/report/"`)
	done := part(msgs, "done")
	assertHas(t, "done", done, "02.b.hurl", "files 1/2")
	if msgs[len(msgs)-1] != done {
		t.Errorf("last message = %q, want the details of the run", msgs[len(msgs)-1])
	}
}

// TestStepStream: a step streams its summary and its tabs.
func TestStepStream(t *testing.T) {
	if _, err := exec.LookPath("hurl"); err != nil {
		t.Skip("no hurl binary")
	}
	root := newRunProject(t, okApp(t).URL)
	m := newModule(root, "")
	file := filepath.Join(root, "tests", "01.s", "01.a.hurl")
	rec := httptest.NewRecorder()

	m.events(rec, httptest.NewRequest("GET", "/api/hurl/events?file="+file+"&index=0", nil))

	msgs := messages(t, rec.Body.String())
	assertHas(t, "summary", part(msgs, "summary"), "passed=1 failed=0")
	assertHas(t, "tabs", part(msgs, "done"), "run-tabs")
}

// TestRunStreamError: a run that cannot start says why in the log and in its
// details.
func TestRunStreamError(t *testing.T) {
	m := newModule(newRunProject(t, "http://localhost:1"), "")
	rec := httptest.NewRecorder()

	m.events(rec, httptest.NewRequest("GET", "/api/hurl/events?suite=99.none", nil))

	msgs := messages(t, rec.Body.String())
	if len(msgs) == 0 {
		t.Fatal("no messages")
	}
	assertHas(t, "log", msgs[0], "alert-error", "suite not found: 99.none")
	assertHas(t, "done", part(msgs, "done"), "run did not start")
}

// TestRunConfMistake: a suite, or a file of it, whose suite.conf is not
// understood does not run with the defaults: the log says what is wrong there.
func TestRunConfMistake(t *testing.T) {
	stend := newCallLog(t, http.StatusOK)
	root := newResetProject(t, stend.URL, map[string]string{
		"1.good": "before = none\n", "2.typo": "before = none\n[matrx]\nlocale = en\n"})
	file := url.QueryEscape(filepath.Join(root, "tests", "2.typo", "a.hurl"))
	for _, query := range []string{"suite=2.typo", "suite=all", "file=" + file} {
		msgs := runEvents(t, newModule(root, stend.URL), query)
		if len(msgs) == 0 {
			t.Fatalf("%s: no messages", query)
		}
		assertHas(t, query, msgs[0], "alert-error",
			"suite 2.typo: suite.conf:2: unknown section [matrx]")
	}
	if len(stend.calls) > 0 {
		t.Errorf("calls = %q, want none", stend.calls)
	}
}
