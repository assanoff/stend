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

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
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
// orders with a manifest and two runs, the newer running; legacy without one, with a run that passed; billing
// without runs; old, removed.
type pagesBed struct {
	s               *Server
	dir             string // the directory of orders
	passed, running history.Run
	legacy          history.Run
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
	running, err := s.store.CreateRun(ctx, history.NewRun{
		ProjectID: orders.ID, Dir: b.dir, Stand: "stend-orders",
		PID: os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	b.running = running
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
	nr.PID = os.Getpid()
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
		"/runs": "Runs", "/envs": "Environments"} {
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
		`title="No .stend/stend.yaml: stend suite records its runs">`+
			`no manifest</span>`,
		`<a class="run-id" href="/runs/`+b.legacy.ID+`">`+b.legacy.ID+`</a>`,
		`<span class="tag tag-error run-status">failed</span>`,
		`<b>1</b> passed, <b>1</b> failed`, timeHTML(b.legacy.StartedAt))
	wantHas(t, rows[2], `<a href="/runs?project=orders">orders</a>`,
		`<td class="project-dir">`+html.EscapeString(b.dir)+`</td>`,
		`href="/runs/`+b.running.ID+`"`,
		`run-status">running`, timeHTML(b.running.StartedAt))
	wantHasNot(t, rows[2], b.passed.ID)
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
// filter.
func TestRunsPage(t *testing.T) {
	s, _ := newEventsServer(t, &fakeDriver{}, t.TempDir())
	b := fillPages(t, s)
	tests := []struct {
		query  string
		events string
		runs   []history.Run
	}{
		{query: "", events: "/events?page=runs",
			runs: []history.Run{b.legacy, b.running, b.passed}},
		{query: "?project=orders",
			events: "/events?page=runs&project=orders",
			runs:   []history.Run{b.running, b.passed}},
		{query: "?status=failed&project=",
			events: "/events?page=runs&status=failed",
			runs:   []history.Run{b.legacy}},
		{query: "?project=orders&status=passed&limit=1",
			events: "/events?limit=1&page=runs&project=orders&status=passed",
			runs:   []history.Run{b.passed}},
		{query: "?limit=2", events: "/events?limit=2&page=runs",
			runs: []history.Run{b.legacy, b.running}},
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
		`<tr id="run-`+b.running.ID+`" class="run-row is-running">`,
		`<span class="tag tag-info run-status">running</span>`,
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
		"?status=done":           "status done: want running, passed",
		"?limit=-1":              "limit -1: want a number, 0 for all",
		"?project=x&limit=lots":  "limit lots: want a number",
		"?status=Passed&limit=1": "status Passed: want running",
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
	for _, path := range []string{"/projects", "/runs",
		"/runs/AAAAAAAAAAAAAAAA", "/envs"} {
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

// runBed is a running server whose history holds a run of each kind the
// run page shows, of the project orders (with a manifest) and legacy
// (without one).
type runBed struct {
	s   *Server
	dir string // the directory of orders
	// running runs in a terminal on the copy b, with results of a matrix
	// suite and of a plain one out of 10, and no files yet.
	running history.Run
	// passed ran in a terminal, with a report and a coverage report.
	passed history.Run
	// failed is a rerun of passed by the agent of v0.7, with a log.
	failed history.Run
	// canceled was canceled in the queue of v0.7 and unstarted left there;
	// interrupted lost its process.
	canceled, unstarted, interrupted history.Run
	// legacy ran in a terminal without a manifest, with a report.
	legacy history.Run
}

// newRunBed returns a new runBed.
func newRunBed(t *testing.T) *runBed {
	t.Helper()
	ctx := t.Context()
	b := &runBed{dir: newProject(t, "orders")}
	var orders history.Project
	b.s, orders = newEventsServer(t, &fakeDriver{}, b.dir)
	s := b.s
	for _, name := range []string{"", "b"} {
		id := "stend-orders"
		if name != "" {
			id += "_" + name
		}
		if err := s.store.EnsureEnv(ctx, id, orders.ID, b.dir,
			name); err != nil {
			t.Fatal(err)
		}
	}
	must := func(r history.Run, err error) history.Run {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	reread := func(r history.Run) history.Run {
		t.Helper()
		return must(s.store.Run(ctx, r.ID))
	}

	b.passed = finished(t, s, history.NewRun{ProjectID: orders.ID,
		Dir: b.dir, Stand: "stend-orders", StendVersion: "v1.2.3",
		Revision: "0123456789abcdef0123456789abcdef01234567", Dirty: true},
		history.Passed, true)
	writeFile(t, filepath.Join(s.store.RunDir(b.passed.ID), "report",
		"index.html"), "<p>report</p>")
	writeFile(t, filepath.Join(s.store.RunDir(b.passed.ID), "coverage",
		"index.html"), "<p>coverage</p>")

	onStand := history.NewRun{ProjectID: orders.ID, Dir: b.dir,
		Stand: "stend-orders", StendVersion: "v0.7.2"}
	b.failed = finished(t, s, onStand, history.Failed)
	rewriteRun(t, s, b.failed.ID, "trigger = 'ui', pid = 777, pgid = 778, "+
		"rerun_of = '"+b.passed.ID+"'")
	b.failed = reread(b.failed)
	writeFile(t, filepath.Join(s.store.RunDir(b.failed.ID), history.LogFile),
		"[AGENT] stend up\n<up> done\n")

	b.canceled = finished(t, s, onStand, history.Passed)
	rewriteRun(t, s, b.canceled.ID, queuedRow+", status = 'canceled', "+
		"cancel = 1, rerun_of = '"+b.passed.ID+"'")
	b.canceled = reread(b.canceled)
	b.unstarted = finished(t, s, onStand, history.Passed)
	rewriteRun(t, s, b.unstarted.ID, queuedRow+", finished_at = NULL")

	old := time.Now().Add(-history.StaleAfter - time.Minute)
	st, err := history.Open(ctx, s.cfg.Home,
		history.WithClock(func() time.Time { return old }))
	if err != nil {
		t.Fatal(err)
	}
	b.interrupted = must(st.CreateRun(ctx, history.NewRun{
		ProjectID: orders.ID, Dir: b.dir, Stand: "stend-orders",
		PID: 4242}))
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.InterruptStale(ctx); err != nil {
		t.Fatal(err)
	}
	b.interrupted = reread(b.interrupted)
	b.unstarted = reread(b.unstarted)

	legacy, err := s.store.EnsureProject(ctx, "legacy", "/src/legacy",
		false)
	if err != nil {
		t.Fatal(err)
	}
	b.legacy = finished(t, s, history.NewRun{ProjectID: legacy.ID,
		Dir: "/src/legacy"}, history.Passed, true)
	writeFile(t, filepath.Join(s.store.RunDir(b.legacy.ID), "report",
		"index.html"), "<p>report</p>")

	b.running = must(s.store.CreateRun(ctx, history.NewRun{
		ProjectID: orders.ID, Dir: b.dir, Stand: "stend-orders_b",
		Name: "b", PID: os.Getpid()}))
	for _, res := range []history.Result{
		{File: "tests/01.orders/01.create.hurl", Variant: "locale=en",
			OK: true, TimeMS: 12, AssertsOK: 2, Asserts: 2},
		{File: "tests/01.orders/01.create.hurl", Variant: "locale=de",
			OK: true},
		{File: "tests/01.orders/02.list.hurl", Variant: "locale=en",
			OK: true},
		{File: "tests/01.orders/02.list.hurl", Variant: "locale=de",
			AssertsOK: 1, Asserts: 3},
		{File: "tests/02.billing/01.pay.hurl", OK: true},
		{File: "tests/02.billing/02.refund.hurl"},
	} {
		if _, err := s.store.AddResult(ctx, b.running.ID, res); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := s.store.SetTotal(ctx, b.running.ID, 10); err != nil ||
		!ok {
		t.Fatalf("SetTotal: %t, %v", ok, err)
	}
	b.running = reread(b.running)
	return b
}

// wantRunPage checks that the page of the run id is the run page whose
// parts and log are what its live events start with, and returns the page
// and the markup of its parts, by name; log tells whether the run has
// lines of log.
func wantRunPage(t *testing.T, s *Server, id string,
	log bool) (string, map[string]string) {
	t.Helper()
	body := page(t, s, "/runs/"+id, 200).body
	wantHas(t, body, "<title>Run "+id+" - stend</title>",
		`<a href="/runs" class="nav-link active" hx-boost="true">Runs</a>`,
		`<section class="run-page" hx-sse:connect="/events?run=`+id+
			`" hx-config="sse.reconnectMaxDelay:5s" `+
			`hx-target="find [data-sse-log]" `+
			`hx-swap="beforeend scroll:bottom settle:0">`)
	e := openEvents(t, s, "?run="+id)
	parts := map[string]string{}
	for _, name := range []string{partStatus, partInputs, partFiles,
		partResults} {
		m := e.next()
		markup, ok := strings.CutPrefix(m, part(name))
		if !ok {
			t.Fatalf("the stream sends\n%s\nfor its part %s", m, name)
		}
		markup = strings.TrimSuffix(markup, "</div>")
		if !strings.Contains(body, "data-sse-"+name+">"+markup+"</div>") {
			t.Errorf("the page shows no part %s as the stream sends it:\n"+
				"%s\npage:\n%s", name, markup, body)
		}
		parts[name] = markup
	}
	if m := e.next(); m != part(partLog)+"</div>" {
		t.Errorf("the log emptied: %q", m)
	}
	if log {
		parts[partLog] = e.next()
	}
	if !strings.Contains(body, "data-sse-log>"+parts[partLog]+"</div>") {
		t.Errorf("the page shows no log as the stream sends it:\n%s\n"+
			"page:\n%s", parts[partLog], body)
	}
	return body, parts
}

// TestRunPage: the page of each kind of run shows its status, its
// inputs, its files, its results as a tree and its log, in the markup its
// live events start with; the runs the queue and the agent of v0.7 left are
// shown too.
func TestRunPage(t *testing.T) {
	b := newRunBed(t)
	tests := []struct {
		name     string
		run      history.Run
		log      bool
		has, not map[string][]string // by part; "" for the page
	}{
		{name: "running in a terminal", run: b.running,
			has: map[string][]string{
				partStatus: {`run-status">running<`,
					"<b>4</b> passed, <b>2</b> failed of 10</span>"},
				partInputs: {"<dt>Stand</dt><dd><span class=\"code\">" +
					"stend-orders_b</span> (the copy b) <a " +
					`class="run-stand-link" href="/envs/stend-orders_b/">`,
					"<dd>stend suite in a terminal</dd>",
					"<dd>unknown: not in git</dd>"},
				partFiles: {"No files yet: the report and the coverage " +
					"report are kept when the run ends."},
				"": {"No log is kept for this run: stend suite prints its " +
					"output in its terminal."},
			},
			not: map[string][]string{partInputs: {"Rerun of"}, partFiles: {"<a "}}},
		{name: "passed", run: b.passed,
			has: map[string][]string{
				partStatus: {`run-status">passed<`, ", took "},
				partInputs: {`<a href="/runs?project=orders">orders</a>`,
					`<span class="code">` + html.EscapeString(b.dir),
					`<span class="code" title="0123456789abcdef0123456789` +
						`abcdef01234567">0123456789ab</span> with ` +
						"uncommitted changes",
					`<dd><span class="code">v1.2.3</span></dd>`},
				partFiles: {`<a href="/runs/` + b.passed.ID + `/report/">`,
					`<a href="/runs/` + b.passed.ID + `/coverage/">`},
			},
			not: map[string][]string{partFiles: {"log.txt", "No ", "earlier runs"}}},
		{name: "failed, of the agent of v0.7", run: b.failed, log: true,
			has: map[string][]string{
				partStatus: {`run-status">failed<`},
				partInputs: {"<dd>the button Rerun of stend server v0.7</dd>",
					`<dt>Rerun of</dt><dd><a class="run-id" href="/runs/` +
						b.passed.ID + `">`,
					"unknown: not in git"},
				partFiles: {`<a href="/runs/` + b.failed.ID + `/log.txt">`},
				partLog: {"<div>[AGENT] stend up</div>\n" +
					"<div>&lt;up&gt; done</div>"},
			},
			not: map[string][]string{partFiles: {"report/", "coverage/"}}},
		{name: "canceled in the queue", run: b.canceled,
			has: map[string][]string{
				partStatus: {`run-status">canceled<`},
				partInputs: {"<dd>stend rerun of stend v0.7</dd>"},
				partFiles: {"No report, coverage report or log is kept " +
					"for this run."},
				"": {"No log is kept for this run: "},
			},
			not: map[string][]string{partStatus: {"run-counts"}}},
		{name: "left in the queue", run: b.unstarted,
			has: map[string][]string{
				partStatus: {`run-status">interrupted<`,
					`<p class="run-error">it never started: stend has no ` +
						"queue any more</p>"},
			},
			not: map[string][]string{partStatus: {"run-counts"}}},
		{name: "interrupted", run: b.interrupted,
			has: map[string][]string{
				partStatus: {`run-status">interrupted<`,
					`<p class="run-error">its process (pid 4242) gave no ` +
						"heartbeat"},
			}},
		{name: "without a manifest", run: b.legacy,
			has: map[string][]string{
				partInputs: {"<dt>Stand</dt><dd>none: tested without " +
					`<span class="code">.stend/stend.yaml</span></dd>`},
				partFiles: {`<a href="/runs/` + b.legacy.ID + `/report/">`,
					"The report may hold earlier runs too"},
			},
			not: map[string][]string{partInputs: {"/envs/"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, shown := wantRunPage(t, b.s, tt.run.ID, tt.log)
			check := func(name string, parts []string, has bool) {
				t.Helper()
				in := body
				if name != "" {
					in = shown[name]
				}
				if has {
					wantHas(t, in, parts...)
				} else {
					wantHasNot(t, in, parts...)
				}
			}
			for name, parts := range tt.has {
				check(name, parts, true)
			}
			for name, parts := range tt.not {
				check(name, parts, false)
			}
		})
	}
}

// TestRunResults: the results of a run are a tree of their suites, in the
// order they ran, the files of a suite and the variants of a file; what
// failed comes first in a suite and in a file.
func TestRunResults(t *testing.T) {
	results := []history.Result{
		{File: "tests/01.orders/01.create.hurl", Variant: "locale=en",
			OK: true},
		{File: "tests/01.orders/02.list.hurl", Variant: "locale=en",
			OK: true},
		{File: "tests/01.orders/02.list.hurl", Variant: "locale=de"},
		{File: "tests/01.orders/01.create.hurl", Variant: "locale=de",
			OK: true},
		{File: "tests/02.billing/01.pay.hurl", OK: true},
		{File: "tests/02.billing/02.refund.hurl"},
		{File: "tests/03.users/01.add.hurl", OK: true},
	}
	got := runResults(results)
	nameRE := regexp.MustCompile(
		`class="run-(?:suite-name|file|variant)">([^<]*)<`)
	var order []string
	for _, n := range nameRE.FindAllStringSubmatch(got, -1) {
		order = append(order, n[1])
	}
	want := []string{"01.orders", "02.list.hurl", "[locale=de]",
		"[locale=en]", "01.create.hurl", "[locale=en]", "[locale=de]",
		"02.billing", "02.refund.hurl", "01.pay.hurl", "03.users",
		"01.add.hurl"}
	if strings.Join(order, " ") != strings.Join(want, " ") {
		t.Errorf("the tree is\n%v\nwant\n%v\n%s", order, want, got)
	}
	wantHas(t, got,
		`<li class="run-suite is-failed"><span class="run-suite-name">`+
			`01.orders</span> <span class="run-suite-count">3/4</span>`,
		`<li class="run-file-group is-failed"><span class="run-file">`+
			`02.list.hurl</span> <span class="run-file-count">1/2</span>`,
		`<li class="run-file-group is-ok"><span class="run-file">`+
			`01.create.hurl</span> <span class="run-file-count">2/2</span>`,
		`<li class="run-suite is-ok"><span class="run-suite-name">`+
			`03.users</span> <span class="run-suite-count">1/1</span>`)
	if strings.Count(got, "run-file-group") != 2 {
		t.Errorf("files of a suite without a matrix are grouped:\n%s", got)
	}
	if got := runResults(nil); got != `<p class="text-muted">no results `+
		"yet</p>\n" {
		t.Errorf("no results: %q", got)
	}
}

// TestRunPage_NotFound: the page of a run the history does not know says
// so, and connects to no events.
func TestRunPage_NotFound(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	for path, id := range map[string]string{
		"/runs/NOSUCHRUN2345678": "NOSUCHRUN2345678",
		"/runs/%3Cb%3E":          "<b>",
	} {
		a := page(t, s, path, 404)
		wantHas(t, a.body, "<title>Run "+html.EscapeString(id)+
			" - stend</title>", `<div class="alert alert-error run-alert" `+
			`role="alert">no run `+html.EscapeString(id)+`</div>`)
		wantHasNot(t, a.body, "hx-sse:connect", "data-sse-", "<b>")
	}
}

// envsBed is a running server whose history holds a stand of each kind the
// environments page shows: of the project orders, stend-orders, up, whose
// latest run passed, and stend-orders_b, not up, with a failed one; and
// stend-billing, of another checkout, without runs.
type envsBed struct {
	s   *Server
	dir string // the directory of orders
	// passed ran on stend-orders, failed on stend-orders_b.
	passed, failed history.Run
}

// newEnvsBed returns a new envsBed.
func newEnvsBed(t *testing.T) *envsBed {
	t.Helper()
	ctx := t.Context()
	drv := &fakeDriver{
		services: map[string][]environ.Service{"stend-orders": upServices},
		errs: map[string]error{"stend-billing": &compose.ForeignError{
			ID: "stend-billing", Dir: "/elsewhere/billing"}},
	}
	b := &envsBed{dir: newProject(t, "orders")}
	var orders history.Project
	b.s, orders = newEventsServer(t, drv, b.dir)
	s := b.s
	billingDir := newProject(t, "billing")
	billing, err := s.store.EnsureProject(ctx, "billing", billingDir, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []struct {
		id, dir, name string
		project       int64
	}{
		{"stend-orders", b.dir, "", orders.ID},
		{"stend-orders_b", b.dir, "b", orders.ID},
		{"stend-billing", billingDir, "", billing.ID},
	} {
		if err := s.store.EnsureEnv(ctx, e.id, e.project, e.dir,
			e.name); err != nil {
			t.Fatal(err)
		}
	}
	b.passed = finished(t, s, history.NewRun{ProjectID: orders.ID,
		Dir: b.dir, Stand: "stend-orders"}, history.Passed, true)
	b.failed = finished(t, s, history.NewRun{ProjectID: orders.ID,
		Dir: b.dir, Stand: "stend-orders_b", Name: "b"}, history.Failed)
	return b
}

// envRowsRE finds the rows of the environments list, with their ids.
var envRowsRE = regexp.MustCompile(`(?s)<tr id="env-([^"]+)".*?</tr>`)

// envRows returns the rows of the environments list in body, by id, and
// the ids in their order.
func envRows(body string) (map[string]string, []string) {
	rows := map[string]string{}
	var ids []string
	for _, m := range envRowsRE.FindAllStringSubmatch(body, -1) {
		rows[m[1]] = m[0]
		ids = append(ids, m[1])
	}
	return rows, ids
}

// TestEnvsPage: the stands of the history by id, each with its state and
// why it is not up, its latest run and the link to its UI through the
// proxy. The page shows the list its live events start with.
func TestEnvsPage(t *testing.T) {
	b := newEnvsBed(t)
	a := page(t, b.s, "/envs", 200)
	wantHas(t, a.body, "<title>Environments - stend</title>",
		`<a href="/envs" class="nav-link active" hx-boost="true">`+
			`Environments</a>`,
		`<div hidden hx-sse:connect="/events?page=envs" `+
			`hx-config="sse.reconnectMaxDelay:5s"></div>`,
		`<table class="table envs-table">`)
	wantHasNot(t, a.body, "envs-empty", "<form")
	rows, ids := envRows(a.body)
	if got := strings.Join(ids, " "); got != "stend-billing stend-orders "+
		"stend-orders_b" {
		t.Errorf("stands %s, want all of them by id", got)
	}
	tests := []struct {
		id       string
		has, not []string
	}{
		{id: "stend-orders", has: []string{
			`<tr id="env-stend-orders" class="env-row is-up">`,
			`<a href="/envs/stend-orders/" title="Open its UI through ` +
				`stend server at orders.localhost">stend-orders<svg`,
			`<td class="env-dir">` + html.EscapeString(b.dir) + `</td>`,
			`<span class="tag tag-success env-state">up</span></td>`,
			`<td class="env-last"><a href="/runs/` + b.passed.ID + `">` +
				b.passed.ID + `</a> <span class="tag tag-success ` +
				`run-status">passed</span></td>`},
			not: []string{"env-message"}},
		{id: "stend-orders_b", has: []string{
			`<tr id="env-stend-orders_b" class="env-row is-down">`,
			`title="Open its UI through stend server at ` +
				`b.orders.localhost"`,
			`<span class="tag tag-gray env-state">down</span>` +
				`<p class="env-message">the stand stend-orders_b is not up: `,
			`<a href="/runs/` + b.failed.ID + `">`,
			`run-status">failed</span>`}},
		{id: "stend-billing", has: []string{
			`<tr id="env-stend-billing" class="env-row is-foreign">`,
			`<span class="tag tag-warning env-state">foreign</span>` +
				`<p class="env-message">`,
			"belongs to /elsewhere/billing",
			`<td class="env-last"></td>`}},
	}
	for _, tt := range tests {
		wantHas(t, rows[tt.id], tt.has...)
		wantHasNot(t, rows[tt.id], tt.not...)
	}

	// The stream of the page starts with the same list.
	tbody := regexp.MustCompile(`(?s)<tbody id="envs-rows"[^>]*>.*?</tbody>`).
		FindString(a.body)
	e := openEvents(t, b.s, "?page=envs")
	sent := strings.Replace(e.next(), ` hx-swap-oob="true"`, "", 1)
	if sent != tbody {
		t.Errorf("the page shows\n%s\nthe stream sends\n%s", tbody, sent)
	}
}

// TestEnvsPage_Empty: a history without stands shows a list that says so,
// connected to the events that bring the first one.
func TestEnvsPage_Empty(t *testing.T) {
	s := newServer(t, Config{Driver: &fakeDriver{}})
	a := page(t, s, "/envs", 200)
	wantHas(t, a.body,
		`<div hidden hx-sse:connect="/events?page=envs" `+
			`hx-config="sse.reconnectMaxDelay:5s"></div>`,
		"<tbody id=\"envs-rows\">\n<tr class=\"envs-empty\"><td colspan=\"4\">"+
			"No environments yet: stend suite records the stand of a "+
			"project with .stend/stend.yaml here.</td></tr>\n</tbody>")
}
