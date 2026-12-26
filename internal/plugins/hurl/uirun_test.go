package hurl

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// drain returns every message waiting for the page.
func drain(ch <-chan string) []string {
	var msgs []string
	for {
		select {
		case m := <-ch:
			msgs = append(msgs, m)
		default:
			return msgs
		}
	}
}

// TestUIRunGoesLive: a run from the UI reaches the live progress file by file,
// the asserts counted from its report, and ends; a run as plain HTTP is no test
// run and leaves the navigation alone.
func TestUIRunGoesLive(t *testing.T) {
	if _, err := exec.LookPath("hurl"); err != nil {
		t.Skip("no hurl binary")
	}
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer app.Close()
	root := t.TempDir()
	dir := filepath.Join(root, "tests", "01.s")
	a, b := filepath.Join(dir, "01.a.hurl"), filepath.Join(dir, "02.b.hurl")
	files := map[string]string{
		a:                                "GET {{app}}/\nHTTP 200\n[Asserts]\njsonpath \"$.ok\" == true\n",
		b:                                "GET {{app}}/\nHTTP 500\n",
		filepath.Join(dir, "vars.env"):   "app=" + app.URL + "\n",
		filepath.Join(dir, "suite.conf"): "before = none\n",
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for p, body := range files {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := newModule(root, "")
	ch, _, cancel := m.live.subscribe(m.navServices())
	defer cancel()
	service := filepath.Base(root)

	m.events(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/hurl/events?suite=01.s", nil))

	msgs := drain(ch)
	if len(msgs) != 6 {
		t.Fatalf("the page got %d messages, want 6 (start, a running, a done, b running, b done, end):\n%s",
			len(msgs), strings.Join(msgs, "\n"))
	}
	assertHas(t, "start", status(t, msgs[0], service), "is-running", "0/2")
	assertHas(t, "a running", slot(t, msgs[1], a), "is-running")
	assertHas(t, "a done", slot(t, msgs[2], a), "is-ok", "fr-asserts")
	assertHas(t, "b running", slot(t, msgs[3], b), "is-running")
	assertHas(t, "b done", slot(t, msgs[4], b), "is-fail", "fr-asserts")
	assertHas(t, "end", status(t, msgs[5], service), "is-fail", "1/2")

	m.events(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/hurl/events?suite=01.s&mode=http", nil))

	if msgs := drain(ch); len(msgs) != 0 {
		t.Errorf("a plain HTTP run reaches the navigation: %s", strings.Join(msgs, "\n"))
	}
}

// leavingApp is an app whose first request makes the page of the run go
// (leave); it counts its requests.
type leavingApp struct {
	*httptest.Server
	mu       sync.Mutex
	requests int
}

func newLeavingApp(t *testing.T, leave func()) *leavingApp {
	t.Helper()
	a := &leavingApp{}
	a.Server = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.requests++
		first := a.requests == 1
		a.mu.Unlock()
		if !first {
			return
		}
		leave()
		// a run tied to its page is killed here, a detached one gets its answer.
		select {
		case <-r.Context().Done():
		case <-time.After(300 * time.Millisecond):
		}
	}))
	t.Cleanup(a.Close)
	return a
}

// count is the number of requests the app got.
func (a *leavingApp) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.requests
}

// TestUIRunOutlivesItsPage: a test run whose page goes in the middle of a file
// (the run view is swapped out, the page is closed) goes on to its end, as a run
// of `stend suite` does: the navigation shows it to the end.
func TestUIRunOutlivesItsPage(t *testing.T) {
	if _, err := exec.LookPath("hurl"); err != nil {
		t.Skip("no hurl binary")
	}
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	app := newLeavingApp(t, leave)
	root := newRunProject(t, app.URL)
	a := filepath.Join(root, "tests", "01.s", "01.a.hurl")
	m := newModule(root, "")
	ch, _, cancel := m.live.subscribe(m.navServices())
	defer cancel()
	req := httptest.NewRequest("GET", "/api/hurl/events?suite=01.s", nil).WithContext(ctx)

	m.events(httptest.NewRecorder(), req)

	msgs := drain(ch)
	if len(msgs) != 6 {
		t.Fatalf("the page got %d messages, want 6 (start, 2 × running and done, end):\n%s",
			len(msgs), strings.Join(msgs, "\n"))
	}
	assertHas(t, "a done", slot(t, msgs[2], a), "is-ok")
	assertHas(t, "end", status(t, msgs[5], filepath.Base(root)), "is-fail", "1/2")
	if n := app.count(); n != 2 {
		t.Errorf("the app got %d requests, want 2: both files run", n)
	}
}

// TestHTTPRunStopsWithItsPage: a run as plain HTTP is only a view: when its page
// goes, the file in flight is killed and no other file runs.
func TestHTTPRunStopsWithItsPage(t *testing.T) {
	if _, err := exec.LookPath("hurl"); err != nil {
		t.Skip("no hurl binary")
	}
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	app := newLeavingApp(t, leave)
	m := newModule(newRunProject(t, app.URL), "")
	req := httptest.NewRequest("GET", "/api/hurl/events?suite=01.s&mode=http", nil).WithContext(ctx)

	m.events(httptest.NewRecorder(), req)

	if n := app.count(); n != 1 {
		t.Errorf("the app got %d requests, want 1: the run stops with its page", n)
	}
}
