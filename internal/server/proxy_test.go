package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/manifest"
)

// countingDriver is a fakeDriver that counts the lookups of each stand
// and, while gate is set, holds them until it is closed.
type countingDriver struct {
	fakeDriver
	calls map[string]int
	gate  chan struct{}
}

func (d *countingDriver) Services(ctx context.Context,
	env *environ.Env) ([]environ.Service, error) {
	d.mu.Lock()
	d.calls[env.ID()]++
	gate := d.gate
	d.mu.Unlock()
	if gate != nil {
		<-gate
	}
	return d.fakeDriver.Services(ctx, env)
}

// set makes the stand id have services, or fail with err.
func (d *countingDriver) set(id string, services []environ.Service,
	err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.services[id], d.errs[id] = services, err
}

// count returns how many times the stand id was looked up.
func (d *countingDriver) count(id string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls[id]
}

// sidecarAt returns the services of a stand that is up, whose sidecar
// publishes its port at addr.
func sidecarAt(addr string) []environ.Service {
	return []environ.Service{
		{Name: "app", State: "running", Ports: []environ.Port{
			{Target: 8080, Protocol: "tcp", Addr: "127.0.0.1:49154"}}},
		{Name: manifest.DefaultStendService, State: "running",
			Ports: []environ.Port{{Target: manifest.DefaultStendPort,
				Protocol: "tcp", Addr: addr}}},
	}
}

// proxyBed is a server whose fake driver puts the sidecars of the stands
// at backends of the test, with the cache of the proxy on a test clock.
type proxyBed struct {
	t     *testing.T
	s     *Server
	drv   *countingDriver
	clock *testClock
	dirs  map[string]string // the directories of the projects
}

func newProxyBed(t *testing.T) *proxyBed {
	drv := &countingDriver{calls: map[string]int{}}
	drv.services = map[string][]environ.Service{}
	drv.errs = map[string]error{}
	s := newServer(t, Config{Driver: drv})
	clock := &testClock{t: time.Now()}
	s.proxy.now = clock.now
	return &proxyBed{t: t, s: s, drv: drv, clock: clock,
		dirs: map[string]string{}}
}

// stand records the stand name of project in the history, the project in
// a directory of its own, and returns its id.
func (b *proxyBed) stand(project, name string) string {
	b.t.Helper()
	ctx := b.t.Context()
	dir, ok := b.dirs[project]
	if !ok {
		dir = newProject(b.t, project)
		b.dirs[project] = dir
	}
	p, err := b.s.store.EnsureProject(ctx, project, dir, true)
	if err != nil {
		b.t.Fatal(err)
	}
	id := environ.IDPrefix + project
	if name != "" {
		id += "_" + name
	}
	if err := b.s.store.EnsureEnv(ctx, id, p.ID, dir, name); err != nil {
		b.t.Fatal(err)
	}
	return id
}

// up brings the stand id up with its sidecar served by h, and returns the
// sidecar.
func (b *proxyBed) up(id string, h http.Handler) *httptest.Server {
	srv := httptest.NewServer(h)
	b.t.Cleanup(srv.Close)
	b.drv.set(id, sidecarAt(srv.Listener.Addr().String()), nil)
	return srv
}

// get sends GET url to the server and returns the answer.
func (b *proxyBed) get(url string) answer {
	return serve(b.s.Handler(), httptest.NewRequest("GET", url, nil))
}

// named answers the name of the sidecar.
func named(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, name)
	})
}

// echo is a sidecar that answers 201 with what it got, as JSON, and an
// htmx header.
func echo(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("HX-Trigger", "saved")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(echoed{
			Sidecar: name, Method: r.Method, URI: r.RequestURI,
			Host: r.Host, Body: string(body),
			HX:  r.Header.Get("HX-Request"),
			XFF: r.Header.Get("X-Forwarded-For"),
			XFH: r.Header.Get("X-Forwarded-Host"),
			XFP: r.Header.Get("X-Forwarded-Proto"),
		})
	})
}

// echoed is what echo got.
type echoed struct {
	Sidecar, Method, URI, Host, Body, HX, XFF, XFH, XFP string
}

// TestProxy_Request: a request goes to the sidecar of the stand of its
// host, the default stand or a copy, with its method, path, query, body,
// headers and Host untouched and X-Forwarded-* set; the answer comes back
// as the sidecar wrote it.
func TestProxy_Request(t *testing.T) {
	b := newProxyBed(t)
	b.up(b.stand("orders", ""), echo("default"))
	b.up(b.stand("orders", "b"), echo("copy b"))

	tests := []struct {
		name, method, url, body string
		want                    echoed
	}{
		{"a page", "GET", "http://orders.localhost:7070/hurl?suite=a%2Fb&x=1",
			"", echoed{Sidecar: "default", Method: "GET",
				URI: "/hurl?suite=a%2Fb&x=1", Host: "orders.localhost:7070",
				HX: "true", XFF: "192.0.2.1", XFH: "orders.localhost:7070",
				XFP: "http"}},
		{"a post of htmx to a copy", "POST",
			"http://B.Orders.LocalHost:7070/api/mocks", `{"path":"/x"}`,
			echoed{Sidecar: "copy b", Method: "POST", URI: "/api/mocks",
				Host: "B.Orders.LocalHost:7070", Body: `{"path":"/x"}`,
				HX: "true", XFF: "192.0.2.1", XFH: "B.Orders.LocalHost:7070",
				XFP: "http"}},
		{"an escaped path", "DELETE",
			"http://orders.localhost/mocks/%E2%9C%93/a%20b%2Fc", "",
			echoed{Sidecar: "default", Method: "DELETE",
				URI: "/mocks/%E2%9C%93/a%20b%2Fc", Host: "orders.localhost",
				HX: "true", XFF: "192.0.2.1", XFH: "orders.localhost",
				XFP: "http"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.url,
				strings.NewReader(tt.body))
			req.Header.Set("HX-Request", "true")
			req.Header.Set("X-Forwarded-For", "10.9.9.9") // not passed on
			a := serve(b.s.Handler(), req)
			got := decodeAs[echoed](t, a, http.StatusCreated)
			if got != tt.want {
				t.Errorf("the sidecar got %+v, want %+v", got, tt.want)
			}
			if a.header.Get("HX-Trigger") != "saved" {
				t.Errorf("headers of the answer %v", a.header)
			}
		})
	}
}

// TestProxy_CrossOrigin: a page of another origin cannot use the UI of a
// stand through the proxy, whatever the method: a no-cors fetch of a
// text/plain body would run a command in the stand, and an image or an
// EventSource of GET /api/hurl/events would run the suites against it. The
// sidecar never gets such a request. Its own pages (htmx calls and live
// streams), an address typed by a person, a link opened in a tab, from
// another site or the pages of stend server, and curl and hurl still reach
// it.
func TestProxy_CrossOrigin(t *testing.T) {
	b := newProxyBed(t)
	var mu sync.Mutex
	var got []string
	b.up(b.stand("orders", ""), http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			got = append(got, r.Method+" "+r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		}))
	const (
		exec   = "/api/docker/exec"
		events = "/api/hurl/events?suite=all&service=orders"
	)
	// fetch returns the Sec-Fetch-* headers of a request of a page: site is
	// how its origin compares to the stand's, mode and dest what makes it.
	fetch := func(site, mode, dest string) map[string]string {
		return map[string]string{"Sec-Fetch-Site": site,
			"Sec-Fetch-Mode": mode, "Sec-Fetch-Dest": dest}
	}
	with := func(h map[string]string, kv ...string) map[string]string {
		for i := 0; i < len(kv); i += 2 {
			h[kv[i]] = kv[i+1]
		}
		return h
	}
	tests := []struct {
		name, method, path string
		header             map[string]string
		status             int
	}{
		{"a no-cors post of another site", "POST", exec, with(
			fetch("cross-site", "no-cors", "empty"),
			"Origin", "https://evil.example", "Content-Type", "text/plain"),
			http.StatusForbidden},
		{"a post of the page of stend server", "POST", exec, map[string]string{
			"Sec-Fetch-Site": "same-site",
			"Origin":         "http://localhost:7070"}, http.StatusForbidden},
		{"an origin of another site", "PUT", exec, map[string]string{
			"Origin": "http://evil.example"}, http.StatusForbidden},
		{"a form of another site posted in a tab", "POST", exec, with(
			fetch("cross-site", "navigate", "document"),
			"Origin", "https://evil.example"), http.StatusForbidden},
		{"an image of another site", "GET", events,
			fetch("cross-site", "no-cors", "image"), http.StatusForbidden},
		{"an EventSource of another site", "GET", events, with(
			fetch("cross-site", "cors", "empty"),
			"Origin", "https://evil.example", "Accept", "text/event-stream"),
			http.StatusForbidden},
		{"a no-cors fetch of the page of stend server", "GET", events,
			fetch("same-site", "no-cors", "empty"), http.StatusForbidden},
		{"a frame in a page of another site", "GET", "/",
			fetch("cross-site", "navigate", "iframe"), http.StatusForbidden},
		{"an EventSource of an old browser", "GET", events, map[string]string{
			"Origin": "https://evil.example"}, http.StatusForbidden},
		{"a page of a sandbox", "GET", events, map[string]string{
			"Origin": "null"}, http.StatusForbidden},
		{"a post of the sidecar's own page", "POST", exec, with(
			fetch("same-origin", "cors", "empty"),
			"Origin", "http://orders.localhost:7070"), http.StatusNoContent},
		{"an EventSource of the sidecar's own page", "GET", events, with(
			fetch("same-origin", "cors", "empty"),
			"Accept", "text/event-stream"), http.StatusNoContent},
		{"an htmx call of the sidecar's own page", "GET", "/api/hurl/nav",
			with(fetch("same-origin", "cors", "empty"), "HX-Request", "true"),
			http.StatusNoContent},
		{"a post of an old browser on the sidecar's page", "POST", exec,
			map[string]string{"Origin": "http://orders.localhost:7070"},
			http.StatusNoContent},
		{"an address typed by a person", "GET", "/api/hurl",
			fetch("none", "navigate", "document"), http.StatusNoContent},
		{"a link of another site opened in a tab", "GET", "/", with(
			fetch("cross-site", "navigate", "document"),
			"Sec-Fetch-User", "?1"), http.StatusNoContent},
		{"a link on the pages of stend server", "GET", "/",
			fetch("same-site", "navigate", "document"), http.StatusNoContent},
		{"curl or hurl", "POST", exec, nil, http.StatusNoContent},
		{"a read of curl or hurl", "GET", events, nil, http.StatusNoContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mu.Lock()
			got = nil
			mu.Unlock()
			req := httptest.NewRequest(tt.method,
				"http://orders.localhost:7070"+tt.path,
				strings.NewReader(`{"cmd":["id"]}`))
			for k, v := range tt.header {
				req.Header.Set(k, v)
			}
			a := serve(b.s.Handler(), req)
			mu.Lock()
			reached := len(got) > 0
			mu.Unlock()
			if a.status != tt.status {
				t.Errorf("%d %s, want %d", a.status, a.body, tt.status)
			}
			if want := tt.status != http.StatusForbidden; reached != want {
				t.Errorf("the sidecar got it: %v, want %v", reached, want)
			}
			if tt.status == http.StatusForbidden {
				wantError(t, a, http.StatusForbidden, "a page of another "+
					"origin cannot use the UI of a stand, only open it in "+
					"a tab")
			}
		})
	}
}

// TestProxy_SSE: the live pages of a sidecar work through the proxy: each
// event comes as the sidecar flushes it, while its stream goes on.
func TestProxy_SSE(t *testing.T) {
	b := newProxyBed(t)
	next := make(chan struct{})
	b.up(b.stand("orders", ""), http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			rc := http.NewResponseController(w)
			for i := 1; ; i++ {
				fmt.Fprintf(w, "data: event %d\n\n", i)
				if err := rc.Flush(); err != nil {
					return
				}
				select {
				case <-next:
				case <-r.Context().Done():
					return
				}
			}
		}))
	front := httptest.NewServer(b.s.Handler())
	t.Cleanup(front.Close) // after the stream is closed

	resp := openStream(t, front.URL+"/live", "orders.localhost:7070")
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type %q", ct)
	}
	lines := readLines(resp.Body)
	for i := 1; i <= 3; i++ {
		want := fmt.Sprintf("data: event %d", i)
		if got := nextLine(t, lines); got != want {
			t.Fatalf("line %q, want %q", got, want)
		}
		if got := nextLine(t, lines); got != "" {
			t.Fatalf("line %q, want the end of the event", got)
		}
		next <- struct{}{} // the sidecar holds the stream until then
	}
}

// openStream opens GET url with the Host host, and closes it at the end of
// the test.
func openStream(t *testing.T, url, host string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %s", url, resp.Status)
	}
	return resp
}

// readLines returns the lines of r as they come; it is closed at the end
// of r.
func readLines(r io.Reader) <-chan string {
	lines := make(chan string, 16)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	return lines
}

// nextLine returns the next line of lines, failing the test when none
// comes in time.
func nextLine(t *testing.T, lines <-chan string) string {
	t.Helper()
	select {
	case line, ok := <-lines:
		if !ok {
			t.Fatal("the stream ended")
		}
		return line
	case <-time.After(wait):
		t.Fatal("no line in time: the proxy holds what the sidecar flushed")
	}
	return ""
}

// TestProxy_Cache: the sidecar of a stand, or the reason there is none,
// is looked up once per targetTTL, and once for the requests that wait
// for the same lookup.
func TestProxy_Cache(t *testing.T) {
	b := newProxyBed(t)
	id := b.stand("orders", "")
	b.up(id, named("orders"))
	const url = "http://orders.localhost:7070/"

	check := func(status, calls int) {
		t.Helper()
		if a := b.get(url); a.status != status {
			t.Errorf("status %d %s, want %d", a.status, a.body, status)
		}
		if n := b.drv.count(id); n != calls {
			t.Errorf("%d lookups, want %d", n, calls)
		}
	}
	check(200, 1)
	check(200, 1)
	b.clock.move(targetTTL - time.Millisecond)
	check(200, 1)
	b.clock.move(time.Millisecond)
	check(200, 2)

	b.drv.set(id, nil, nil) // down; the sidecar found still answers
	check(200, 2)
	b.clock.move(targetTTL)
	check(503, 3)
	b.up(id, named("orders again"))
	check(503, 3)
	b.clock.move(targetTTL)
	check(200, 4)

	// the requests that come while a stand is looked up wait for it
	billing := b.stand("billing", "")
	b.up(billing, named("billing"))
	gate := make(chan struct{})
	b.drv.mu.Lock()
	b.drv.gate = gate
	b.drv.mu.Unlock()
	var wg sync.WaitGroup
	answers := make([]answer, 8)
	for i := range answers {
		wg.Go(func() { answers[i] = b.get("http://billing.localhost/") })
	}
	deadline := time.Now().Add(wait)
	for b.drv.count(billing) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // the others come and wait
	close(gate)
	wg.Wait()
	for i, a := range answers {
		if a.status != 200 || a.body != "billing" {
			t.Errorf("request %d: %d %s", i, a.status, a.body)
		}
	}
	if n := b.drv.count(billing); n != 1 {
		t.Errorf("%d lookups of billing, want 1", n)
	}
}

// TestProxy_NotUp: a stand that is not up, of another checkout or whose
// state is not known answers a page that says so, with its hold and the
// command that starts it, which loads again until the UI answers.
func TestProxy_NotUp(t *testing.T) {
	b := newProxyBed(t)
	ctx := t.Context()
	b.stand("orders", "")
	copyB := b.stand("orders", "b")
	copyC := b.stand("orders", "c")
	copyD := b.stand("orders", "d")
	billing := b.stand("billing", "")
	search := b.stand("search", "")
	b.stand("legacy", "")
	dir := b.dirs["orders"]
	if err := os.RemoveAll(b.dirs["legacy"]); err != nil {
		t.Fatal(err)
	}
	b.drv.set(billing, nil, &compose.ForeignError{ID: billing,
		Dir: "/elsewhere/billing"})
	b.drv.set(search, nil, errors.New("cannot connect to the Docker daemon"))

	until := time.Now().Add(time.Hour)
	for id, by := range map[string]string{copyB: history.ByUser,
		copyC: "RUNID"} {
		if err := b.s.store.Hold(ctx, id, until, by); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-time.Hour)
	st, err := history.Open(ctx, b.s.cfg.Home,
		history.WithClock(func() time.Time { return past }))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Hold(ctx, copyD, past.Add(time.Minute),
		history.ByUser); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		host   string
		status int
		want   []string
		start  string // the command that starts it; "" for none
		hold   string // who holds it; "" for none
	}{
		{"orders.localhost:7070", 503, []string{
			"<title>stend-orders is not up</title>", "is-down",
			"the stand stend-orders is not up: stend up starts it"},
			"stend -C " + dir + " up", ""},
		{"b.orders.localhost:7070", 503, []string{"stend-orders_b is not up",
			"stend up --name b starts it"},
			"stend -C " + dir + " up --name b", "a person"},
		{"c.orders.localhost:7070", 503, nil,
			"stend -C " + dir + " up --name c", "the failed run RUNID"},
		{"d.orders.localhost:7070", 503, nil, // its hold has ended
			"stend -C " + dir + " up --name d", ""},
		{"billing.localhost:7070", 503, []string{
			"stend-billing is the stand of another checkout", "is-foreign",
			"belongs to /elsewhere/billing"}, "", ""},
		{"search.localhost:7070", 502, []string{
			"The UI of stend-search cannot be shown", "is-error",
			"cannot connect to the Docker daemon"}, "", ""},
		{"legacy.localhost:7070", 502, []string{"is-error",
			"no such file or directory"}, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			a := b.get("http://" + tt.host + "/mocks")
			if a.status != tt.status {
				t.Errorf("status %d, want %d", a.status, tt.status)
			}
			checkPage(t, a)
			for _, w := range tt.want {
				if !strings.Contains(a.body, w) {
					t.Errorf("the page does not say %q:\n%s", w, a.body)
				}
			}
			start := `<pre class="stand-start"><code>` + tt.start +
				"</code></pre>"
			if strings.Contains(a.body, "stand-start") != (tt.start != "") ||
				tt.start != "" && !strings.Contains(a.body, start) {
				t.Errorf("the page does not say %q:\n%s", start, a.body)
			}
			hold := "by " + tt.hold + ": the agent runs nothing on it"
			if strings.Contains(a.body, "stand-hold") != (tt.hold != "") ||
				tt.hold != "" && (!strings.Contains(a.body, hold) ||
					!strings.Contains(a.body, "<code>stend env hold stend-")) {
				t.Errorf("the page does not say %q:\n%s", hold, a.body)
			}
		})
	}
}

// checkPage checks that a is a page of the proxy about a stand, which
// loads again and is not kept.
func checkPage(t *testing.T, a answer) {
	t.Helper()
	for k, v := range map[string]string{
		"Content-Type":           "text/html; charset=utf-8",
		"Cache-Control":          "no-store",
		"X-Content-Type-Options": "nosniff",
	} {
		if got := a.header.Get(k); got != v {
			t.Errorf("%s %q, want %q", k, got, v)
		}
	}
	if !strings.HasPrefix(a.body, "<!DOCTYPE html>") || !strings.Contains(
		a.body, `<meta http-equiv="refresh" content="5">`) {
		t.Errorf("not a page that loads again:\n%s", a.body)
	}
}

// TestProxy_Unknown: a host of a stand the history does not know answers
// a page that says so, without a lookup of Docker; a host below localhost
// that is not one of a stand, and a host that is not ours, are refused.
func TestProxy_Unknown(t *testing.T) {
	b := newProxyBed(t)
	b.up(b.stand("orders", ""), named("orders"))
	for host, id := range map[string]string{
		"nope.localhost:7070":     "stend-nope",
		"b.orders.localhost:7070": "stend-orders_b",
	} {
		a := b.get("http://" + host + "/")
		checkPage(t, a)
		if a.status != 404 || !strings.Contains(a.body, "No stand "+id) ||
			!strings.Contains(a.body, "is-unknown") {
			t.Errorf("%s: %d\n%s", host, a.status, a.body)
		}
		if n := b.drv.count(id); n != 0 {
			t.Errorf("%s: %d lookups of Docker", host, n)
		}
	}
	for _, host := range []string{"a.b.orders.localhost:7070",
		"x_y.localhost", "-x.localhost", "default.orders.localhost",
		".localhost", "b..localhost", "orders_b.localhost",
		"evil.example:7070", "orders.localhost.example"} {
		a := b.get("http://" + host + "/")
		wantError(t, a, http.StatusMisdirectedRequest, "unknown host")
	}
}

// TestProxy_GoneAway: a sidecar found up that does not answer is looked up
// again at once: the page says it does not answer, or that its stand is
// down now.
func TestProxy_GoneAway(t *testing.T) {
	b := newProxyBed(t)
	id := b.stand("orders", "")
	sidecar := b.up(id, named("orders"))
	const url = "http://orders.localhost:7070/"
	if a := b.get(url); a.status != 200 || a.body != "orders" {
		t.Fatalf("%d %s", a.status, a.body)
	}
	sidecar.Close()

	a := b.get(url)
	checkPage(t, a)
	if a.status != 502 ||
		!strings.Contains(a.body, "stend-orders does not answer") ||
		!strings.Contains(a.body, "does not answer at "+sidecar.URL) {
		t.Errorf("%d\n%s", a.status, a.body)
	}
	if n := b.drv.count(id); n != 2 {
		t.Errorf("%d lookups, want 2", n)
	}

	b.drv.set(id, nil, nil)
	a = b.get(url)
	if a.status != 503 || !strings.Contains(a.body, "stend-orders is not up") {
		t.Errorf("%d\n%s", a.status, a.body)
	}
	if n := b.drv.count(id); n != 3 {
		t.Errorf("%d lookups, want 3", n)
	}
}

// TestProxy_Stop: the server stops at once with a live page of a stand
// open: the request to the sidecar ends first. A request that comes once
// the proxy stops is told so.
func TestProxy_Stop(t *testing.T) {
	b := newProxyBed(t)
	ended := make(chan struct{})
	b.up(b.stand("orders", ""), http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: on\n\n")
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
			close(ended)
		}))
	stop := start(t, b.s)
	resp := openStream(t, "http://"+b.s.Addr().String()+"/live",
		"orders.localhost")
	lines := readLines(resp.Body)
	for _, want := range []string{"data: on", ""} {
		if got := nextLine(t, lines); got != want {
			t.Fatalf("line %q, want %q", got, want)
		}
	}

	began := time.Now()
	stop()
	if d := time.Since(began); d > shutdownTimeout/2 {
		t.Errorf("the stop took %s", d)
	}
	select {
	case <-ended:
	case <-time.After(wait):
		t.Error("the request to the sidecar goes on")
	}
	select {
	case _, ok := <-lines:
		if ok {
			t.Error("a line after the stop")
		}
	case <-time.After(wait):
		t.Error("the stream goes on after the stop")
	}

	b2 := newProxyBed(t)
	b2.up(b2.stand("orders", ""), named("orders"))
	b2.s.proxy.close()
	a := b2.get("http://orders.localhost/")
	checkPage(t, a)
	if a.status != 503 || !strings.Contains(a.body,
		"stend server is stopping") {
		t.Errorf("%d\n%s", a.status, a.body)
	}
}

// TestOpenEnv: /envs/<id>/ redirects to the host of the stand on the port
// of the request, with the path below it and the query; the UI of the
// stand answers there.
func TestOpenEnv(t *testing.T) {
	b := newProxyBed(t)
	b.up(b.stand("orders", ""), echo("default"))
	b.up(b.stand("orders", "b"), echo("copy b"))
	tests := []struct{ from, to, sidecar, uri string }{
		{"http://localhost:7070/envs/stend-orders/",
			"http://orders.localhost:7070/", "default", "/"},
		{"http://127.0.0.1:7070/envs/stend-orders_b/",
			"http://b.orders.localhost:7070/", "copy b", "/"},
		{"http://[::1]:7070/envs/stend-orders/mocks/a%2Fb?tab=x",
			"http://orders.localhost:7070/mocks/a%2Fb?tab=x", "default",
			"/mocks/a%2Fb?tab=x"},
		{"http://localhost/envs/stend-orders/", "http://orders.localhost/",
			"default", "/"},
	}
	for _, tt := range tests {
		a := b.get(tt.from)
		if a.status != http.StatusFound ||
			a.header.Get("Location") != tt.to {
			t.Errorf("GET %s: %d to %q, want %s", tt.from, a.status,
				a.header.Get("Location"), tt.to)
			continue
		}
		got := decodeAs[echoed](t, b.get(tt.to), http.StatusCreated)
		if got.Sidecar != tt.sidecar || got.URI != tt.uri {
			t.Errorf("GET %s: %s got %s, want %s got %s", tt.to,
				got.Sidecar, got.URI, tt.sidecar, tt.uri)
		}
	}
	if a := b.get("http://localhost:7070/envs/stend-orders"); a.status/100 !=
		3 || a.header.Get("Location") != "/envs/stend-orders/" {
		t.Errorf("without the slash: %d to %q", a.status,
			a.header.Get("Location"))
	}
	for _, id := range []string{"stend-nope", "orders", "stend-orders_"} {
		a := b.get("http://localhost:7070/envs/" + id + "/")
		if a.status != 404 || a.body != "no stand "+id+" in the history\n" {
			t.Errorf("%s: %d %q", id, a.status, a.body)
		}
	}
}

// TestStandOfHost: the stand of a host below localhost, and back.
func TestStandOfHost(t *testing.T) {
	tests := map[string]string{
		"orders.localhost":         "stend-orders",
		"b.orders.localhost":       "stend-orders_b",
		"a1-b.x-2.localhost":       "stend-x-2_a1-b",
		"0.9.localhost":            "stend-9_0",
		"localhost":                "",
		".localhost":               "",
		"a.b.orders.localhost":     "",
		"x_y.localhost":            "",
		"orders_b.localhost":       "",
		"-x.localhost":             "",
		"b.-x.localhost":           "",
		"default.orders.localhost": "",
		"b..localhost":             "",
		"ORDERS.localhost":         "", // hostname lowers the case first
		"orders.localhost.example": "",
		"orders.example":           "",
	}
	for host, want := range tests {
		id, ok := standOfHost(host)
		if id != want || ok != (want != "") {
			t.Errorf("standOfHost(%q) = %q, %t, want %q", host, id, ok, want)
		}
		if !ok {
			continue
		}
		if back, ok := standHost(id); !ok || back != host {
			t.Errorf("standHost(%q) = %q, %t, want %q", id, back, ok, host)
		}
	}
	for _, id := range []string{"orders", "stend-", "stend-orders_",
		"stend-orders_default", "stend-a_b_c", "stend-Orders",
		"stend-orders.b", "stend-_b"} {
		if host, ok := standHost(id); ok {
			t.Errorf("standHost(%q) = %q", id, host)
		}
	}
}

// TestUpCommand: the command that starts a stand quotes a directory a
// shell would split.
func TestUpCommand(t *testing.T) {
	tests := []struct {
		env  history.Env
		want string
	}{
		{history.Env{Dir: "/home/me/src/orders-api"},
			"stend -C /home/me/src/orders-api up"},
		{history.Env{Dir: "/home/me/src/orders", Name: "b"},
			"stend -C /home/me/src/orders up --name b"},
		{history.Env{Dir: "/home/me/my orders"},
			"stend -C '/home/me/my orders' up"},
		{history.Env{Dir: "/home/me/it's $HOME"},
			`stend -C '/home/me/it'\''s $HOME' up`},
	}
	for _, tt := range tests {
		if got := upCommand(tt.env); got != tt.want {
			t.Errorf("upCommand(%+v) = %s, want %s", tt.env, got, tt.want)
		}
	}
}
