package server

import (
	"html"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/history"
)

// page sends GET path to the server s and returns the answer, which must
// be a page of status.
func page(t *testing.T, s *Server, path string, status int) answer {
	t.Helper()
	a := call(s, "GET", path, "")
	wantPage(t, a, status)
	return a
}

// wantPage checks that a is an HTML page of status.
func wantPage(t *testing.T, a answer, status int) {
	t.Helper()
	if a.status != status {
		t.Fatalf("status %d, want %d: %s", a.status, status, a.body)
	}
	if ct := a.header.Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("Content-Type %q", ct)
	}
}

// wantHas checks that body holds every one of parts.
func wantHas(t *testing.T, body string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(body, p) {
			t.Errorf("the page has no %q:\n%s", p, body)
		}
	}
}

// wantHasNot checks that body holds none of parts.
func wantHasNot(t *testing.T, body string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(body, p) {
			t.Errorf("the page has %q:\n%s", p, body)
		}
	}
}

// postForm sends the form of values to path of the server s, as a page of
// the server does, and returns the answer.
func postForm(s *Server, path string, values url.Values) answer {
	req := httptest.NewRequest("POST", "http://localhost:7070"+path,
		strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("HX-Request", "true")
	return serve(s.Handler(), req)
}

// pagesBed is a server whose history holds the projects of the pages:
// orders with a manifest and two runs, the newer queued on its stand
// held by a person; legacy without one, with a run that passed; billing
// without runs; old, removed.
type pagesBed struct {
	s              *Server
	dir            string // the directory of orders
	passed, queued history.Run
	legacy         history.Run
}

// newPagesBed returns a new pagesBed on a server that is not running.
func newPagesBed(t *testing.T) *pagesBed {
	t.Helper()
	s := newServer(t, Config{Driver: &fakeDriver{}})
	return fillPages(t, s)
}

// fillPages writes the history of a pagesBed into the store of s.
func fillPages(t *testing.T, s *Server) *pagesBed {
	t.Helper()
	ctx := t.Context()
	b := &pagesBed{s: s, dir: newProject(t, "orders")}
	project := func(name, dir string, manifest bool) history.Project {
		p, err := s.store.EnsureProject(ctx, name, dir, manifest)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	orders := project("orders", b.dir, true)
	legacy := project("legacy", "/src/legacy", false)
	project("billing", "/src/billing", true)
	project("old", "/src/old", true)
	if err := s.store.RemoveProject(ctx, "old"); err != nil {
		t.Fatal(err)
	}
	if err := s.store.EnsureEnv(ctx, "stend-orders", orders.ID, b.dir,
		""); err != nil {
		t.Fatal(err)
	}
	b.passed = finished(t, s, history.NewRun{ProjectID: orders.ID,
		Dir: b.dir, Stand: "stend-orders"}, history.Passed, true, true)
	queued, err := s.store.Rerun(ctx, b.passed.ID, history.TriggerUI, "v1")
	if err != nil {
		t.Fatal(err)
	}
	err = s.store.Hold(ctx, "stend-orders", time.Now().Add(time.Hour),
		history.ByUser)
	if err != nil {
		t.Fatal(err)
	}
	if b.queued, err = s.store.Run(ctx, queued.ID); err != nil {
		t.Fatal(err)
	}
	b.legacy = finished(t, s, history.NewRun{ProjectID: legacy.ID,
		Dir: "/src/legacy"}, history.Failed, true, false)
	return b
}

// finished records a run of the CLI of nr with the results oks, ended
// with status, and returns it.
func finished(t *testing.T, s *Server, nr history.NewRun,
	status history.Status, oks ...bool) history.Run {
	t.Helper()
	ctx := t.Context()
	nr.Trigger, nr.PID = history.TriggerCLI, os.Getpid()
	r, err := s.store.CreateRun(ctx, nr)
	if err != nil {
		t.Fatal(err)
	}
	for _, ok := range oks {
		if _, err := s.store.AddResult(ctx, r.ID, history.Result{
			File: "tests/01.orders/01.create.hurl", OK: ok}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.store.FinishRun(ctx, r.ID, status, ""); err != nil {
		t.Fatal(err)
	}
	if r, err = s.store.Run(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	return r
}

// TestPages_Shell: the pages are in the shell with the navigation of the
// server, the item of the page active, and none of the sidecar's; the root
// goes to the first page.
func TestPages_Shell(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	nav := map[string]string{
		"projects": `<a href="/projects" class="nav-link" hx-boost="true">` +
			`Projects</a>`,
		"runs": `<a href="/runs" class="nav-link" hx-boost="true">Runs</a>`,
		"envs": `<a href="/envs" class="nav-link" hx-boost="true">` +
			`Environments</a>`,
	}
	for path, title := range map[string]string{"/projects": "Projects",
		"/runs": "Runs"} {
		a := page(t, s, path, 200)
		wantHas(t, a.body, "<title>"+title+" - stend</title>",
			`<script src="/assets/hx-sse.js"></script>`,
			`<a class="navbar-brand" href="/" title="stend">`)
		for slug, link := range nav {
			if "/"+slug == path {
				link = strings.Replace(link, `"nav-link"`,
					`"nav-link active"`, 1)
			}
			wantHas(t, a.body, link)
		}
		wantHasNot(t, a.body, "/api/mockserver", "/api/hurl")
	}

	a := call(s, "GET", "/", "")
	if a.status != 302 || a.header.Get("Location") != "/projects" {
		t.Errorf("GET /: %d to %q, want 302 to /projects", a.status,
			a.header.Get("Location"))
	}
	if a := call(s, "DELETE", "/projects", ""); a.status != 405 {
		t.Errorf("DELETE /projects: %d, want 405", a.status)
	}
}

// TestProjectsPage: the projects of the history by name, each with its
// directory and its latest run; a removed one is not shown; with none, the
// page says how they come.
func TestProjectsPage(t *testing.T) {
	empty := newServer(t, Config{Driver: &fakeDriver{}})
	a := page(t, empty, "/projects", 200)
	wantHas(t, a.body, `<section id="projects">`,
		`hx-post="/projects" hx-target="#projects" hx-select="#projects"`+
			` hx-swap="outerHTML"`,
		`<input id="project-dir" name="dir" type="text"`,
		"No projects yet: stend suite records the project it runs in")
	wantHasNot(t, a.body, "<table", "alert")

	b := newPagesBed(t)
	a = page(t, b.s, "/projects", 200)
	body := a.body
	rows := regexp.MustCompile(`(?s)<tr class="project-row">.*?</tr>`).
		FindAllString(body, -1)
	if len(rows) != 3 {
		t.Fatalf("%d rows, want billing, legacy and orders:\n%s",
			len(rows), body)
	}
	wantHas(t, rows[0], `<a href="/runs?project=billing">billing</a>`,
		`<td class="project-dir">/src/billing</td>`, "no runs")
	wantHasNot(t, rows[0], "no manifest")
	wantHas(t, rows[1], `<a href="/runs?project=legacy">legacy</a>`,
		`title="No .stend/stend.yaml: stend suite records its runs, the `+
			`agent cannot run it">no manifest</span>`,
		`<a class="run-id" href="/runs/`+b.legacy.ID+`">`+b.legacy.ID+`</a>`,
		`<span class="tag tag-error run-status">failed</span>`,
		`<b>1</b> passed, <b>1</b> failed`, timeHTML(b.legacy.StartedAt))
	wantHas(t, rows[2], `<a href="/runs?project=orders">orders</a>`,
		`<td class="project-dir">`+html.EscapeString(b.dir)+`</td>`,
		`href="/runs/`+b.queued.ID+`"`,
		`run-status">waiting: held until`, timeHTML(b.queued.CreatedAt))
	wantHasNot(t, rows[2], b.passed.ID, "passed, ")
	wantHasNot(t, body, "/src/old", "No projects yet")
}

// TestAddProjectPage: the form adds the project of a directory, as the
// API does, and shows it; a directory that is not one is refused with why
// and stays in the form; a page of another site cannot post it.
func TestAddProjectPage(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	dir := newProject(t, "orders")
	sub := filepath.Join(dir, "tests")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	a := postForm(s, "/projects", url.Values{"dir": {" " + sub + "\n"}})
	wantPage(t, a, 200)
	wantHas(t, a.body, `<section id="projects">`,
		`<div class="alert alert-success" role="status">Added the project `+
			`orders: `+html.EscapeString(dir)+`</div>`,
		`<a href="/runs?project=orders">orders</a>`, `value=""`)
	ps, err := s.store.Projects(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || ps[0].Name != "orders" || ps[0].Dir != dir ||
		!ps[0].Manifest {
		t.Fatalf("projects %+v, want orders of %s", ps, dir)
	}

	for given, msg := range map[string]string{
		"":                 "dir: the directory of the project is needed",
		"src/orders":       "dir src/orders: want an absolute path",
		dir + "/no/such/x": "no/such/x",
	} {
		a := postForm(s, "/projects", url.Values{"dir": {given}})
		wantPage(t, a, 400)
		wantHas(t, a.body, `<div class="alert alert-error" role="alert">`,
			html.EscapeString(msg), `value="`+html.EscapeString(given)+`"`,
			`<a href="/runs?project=orders">orders</a>`)
	}
	if ps, err := s.store.Projects(t.Context()); err != nil || len(ps) != 1 {
		t.Errorf("projects %+v, %v: want orders alone", ps, err)
	}

	req := httptest.NewRequest("POST", "http://localhost:7070/projects",
		strings.NewReader("dir=/tmp"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	if a := serve(s.Handler(), req); a.status != 403 {
		t.Errorf("a post of another site: %d %s, want 403", a.status, a.body)
	}
}

// connectRE finds where the runs page connects to its live events.
var connectRE = regexp.MustCompile(`<div hidden hx-sse:connect="([^"]+)" ` +
	`hx-config="sse.reconnectMaxDelay:5s"></div>`)

// tbodyRE finds the body of the runs list.
var tbodyRE = regexp.MustCompile(`(?s)<tbody id="runs-rows"[^>]*>.*?</tbody>`)

// TestRunsPage: the runs of the filter, newest first, in the markup of the
// rows the live events send, and connected to the events of the same
// filter; a queued run on a held stand says so.
func TestRunsPage(t *testing.T) {
	s, _ := newEventsServer(t, &fakeDriver{}, t.TempDir())
	b := fillPages(t, s)
	tests := []struct {
		query  string
		events string
		runs   []history.Run
	}{
		{query: "", events: "/events?page=runs",
			runs: []history.Run{b.legacy, b.queued, b.passed}},
		{query: "?project=orders",
			events: "/events?page=runs&project=orders",
			runs:   []history.Run{b.queued, b.passed}},
		{query: "?status=failed&project=",
			events: "/events?page=runs&status=failed",
			runs:   []history.Run{b.legacy}},
		{query: "?project=orders&status=passed&limit=1",
			events: "/events?limit=1&page=runs&project=orders&status=passed",
			runs:   []history.Run{b.passed}},
		{query: "?limit=2", events: "/events?limit=2&page=runs",
			runs: []history.Run{b.legacy, b.queued}},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			a := page(t, s, "/runs"+tt.query, 200)
			m := connectRE.FindStringSubmatch(a.body)
			if m == nil {
				t.Fatalf("the page connects to no events:\n%s", a.body)
			}
			if got := html.UnescapeString(m[1]); got != tt.events {
				t.Errorf("it connects to %s, want %s", got, tt.events)
			}
			tbody := tbodyRE.FindString(a.body)
			ids := regexp.MustCompile(`<tr id="run-([A-Z2-7]+)"`).
				FindAllStringSubmatch(tbody, -1)
			var got, want []string
			for _, id := range ids {
				got = append(got, id[1])
			}
			for _, r := range tt.runs {
				want = append(want, r.ID)
			}
			if strings.Join(got, " ") != strings.Join(want, " ") {
				t.Errorf("runs %v, want %v", got, want)
			}

			// The stream of the page starts with the same list.
			e := openEvents(t, s, strings.TrimPrefix(tt.events, "/events"))
			sent := strings.Replace(e.next(), ` hx-swap-oob="true"`, "", 1)
			if sent != tbody {
				t.Errorf("the page shows\n%s\nthe stream sends\n%s", tbody,
					sent)
			}
		})
	}

	a := page(t, s, "/runs", 200)
	wantHas(t, a.body, `<table class="table runs-table">`,
		`<tr id="run-`+b.queued.ID+`" class="run-row is-queued">`,
		`<span class="tag tag-gray run-status">waiting: held until `+
			clock(time.Now().Add(time.Hour)),
		`<a href="/runs/`+b.legacy.ID+`">`,
		`<option value="">All projects</option>`,
		`<option value="billing">billing</option>`,
		`<option value="">Any status</option>`,
		`<option value="interrupted">interrupted</option>`)
	wantHasNot(t, a.body, "runs-empty", "Clear", `name="limit"`,
		`<option value="old">`)

	a = page(t, s, "/runs?project=old&status=failed&limit=5", 200)
	wantHas(t, a.body, `<option value="old" selected>old</option>`,
		`<option value="failed" selected>failed</option>`,
		`<input type="hidden" name="limit" value="5">`,
		`<a class="btn btn-ghost" href="/runs">Clear</a>`,
		`<tr class="runs-empty"><td colspan="7">No runs to show`)
}

// TestRunsPage_Empty: a history without runs shows a list that says so,
// connected to the events that bring the first run.
func TestRunsPage_Empty(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	a := page(t, s, "/runs", 200)
	wantHas(t, a.body,
		`<div hidden hx-sse:connect="/events?page=runs" `+
			`hx-config="sse.reconnectMaxDelay:5s"></div>`,
		"<tbody id=\"runs-rows\">\n<tr class=\"runs-empty\"><td colspan=\"7\">"+
			"No runs to show: stend suite records every run of a project "+
			"here.</td></tr>\n</tbody>")
	sel := regexp.MustCompile(`(?s)<select id="runs-project".*?</select>`).
		FindString(a.body)
	if strings.Count(sel, "<option") != 1 ||
		!strings.Contains(sel, `<option value="">All projects</option>`) {
		t.Errorf("projects to filter by: %s, want all of them alone", sel)
	}
}

// TestRunsPage_BadFilter: a filter that is not valid is a page that says
// why, without a list or events, and keeps the filter to correct.
func TestRunsPage_BadFilter(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	for query, msg := range map[string]string{
		"?status=done":           "status done: want queued, running",
		"?limit=-1":              "limit -1: want a number, 0 for all",
		"?project=x&limit=lots":  "limit lots: want a number",
		"?status=Passed&limit=1": "status Passed: want queued",
	} {
		a := page(t, s, "/runs"+query, 400)
		wantHas(t, a.body, `<div class="alert alert-error" role="alert">`+
			html.EscapeString(msg), `<form class="runs-filter"`)
		wantHasNot(t, a.body, "hx-sse:connect", "<table")
	}
}

// TestPages_HistoryError: a page whose history cannot be read is an
// error in plain text, logged.
func TestPages_HistoryError(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/projects", "/runs"} {
		a := call(s, "GET", path, "")
		if a.status != 500 || !strings.HasPrefix(a.header.Get(
			"Content-Type"), "text/plain") {
			t.Errorf("GET %s: %d %q %s, want 500 in plain text", path,
				a.status, a.header.Get("Content-Type"), a.body)
		}
	}
	a := postForm(s, "/projects", url.Values{"dir": {t.TempDir()}})
	if a.status != 500 {
		t.Errorf("POST /projects: %d %s, want 500", a.status, a.body)
	}
}
