package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/history"
)

// quiet is the logger of the servers of the tests: it drops everything.
var quiet = slog.New(slog.DiscardHandler)

// newServer returns a Server of cfg, on a free port of 127.0.0.1 and in a
// home of the test unless cfg names them, closed at the end of the test.
func newServer(t *testing.T, cfg Config) *Server {
	t.Helper()
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:0"
	}
	if cfg.Home == "" {
		cfg.Home = t.TempDir()
	}
	cfg.Logger = quiet
	s, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// start runs s until the end of the test, or until the returned stop,
// which waits for Run to return and fails the test on its error.
func start(t *testing.T, s *Server) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	stopped := false
	stop = func() {
		t.Helper()
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run: %v", err)
			}
		case <-time.After(2 * shutdownTimeout):
			t.Fatal("Run did not return after the end of its context")
		}
	}
	t.Cleanup(stop)
	return stop
}

// client is the HTTP client of the tests: a new connection each time, so
// a request after the stop does not reuse one.
var client = &http.Client{
	Transport: &http.Transport{DisableKeepAlives: true},
	Timeout:   10 * time.Second,
}

// answer is an answer of the server to a test.
type answer struct {
	status int
	header http.Header
	body   string
}

// serve sends req to h and returns the answer.
func serve(h http.Handler, req *http.Request) answer {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return answer{rec.Code, rec.Header(), rec.Body.String()}
}

// TestServer_StartStop: the server answers on a free port of the loopback
// address and stops at the end of its context, closing the port and the
// history.
func TestServer_StartStop(t *testing.T) {
	s := newServer(t, Config{Retention: time.Hour, Agent: true, Workers: 2})
	stop := start(t, s)
	url := "http://" + s.Addr().String()

	resp, err := client.Get(url + "/health")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK ||
		resp.Header.Get("Content-Type") != "application/json" ||
		string(body) != fmt.Sprintf(`{"agent":true,"pid":%d}`, os.Getpid()) {
		t.Errorf("GET /health: %s %q %s", resp.Status,
			resp.Header.Get("Content-Type"), body)
	}

	stop()
	if resp, err := client.Get(url + "/health"); err == nil {
		_ = resp.Body.Close()
		t.Error("the server answers after its stop")
	}
	if _, err := s.store.Runs(t.Context(), history.RunFilter{}); err == nil {
		t.Error("the history is open after the stop")
	}
	if err := s.Close(); err != nil {
		t.Errorf("Close after Run: %v", err)
	}
}

// TestServer_Routes: the routes of the server, by the Host and the origin
// of a request.
func TestServer_Routes(t *testing.T) {
	s := newServer(t, Config{})
	tests := []struct {
		name   string
		method string
		url    string
		site   string // Sec-Fetch-Site
		status int
		body   string
	}{
		{name: "health", method: "GET", url: "http://localhost:7070/health",
			status: 200, body: `{"agent":false,"pid":`},
		{name: "assets", method: "GET",
			url: "http://127.0.0.1:7070/assets/favicon.svg", status: 200,
			body: "<svg"},
		{name: "unknown path", method: "GET",
			url: "http://localhost:7070/nope", status: 404},
		{name: "a post of the same origin reaches the router",
			method: "POST", url: "http://localhost:7070/health",
			site: "same-origin", status: 405},
		{name: "a post of another site is refused first", method: "POST",
			url: "http://localhost:7070/health", site: "cross-site",
			status: 403, body: `"error":"a page of another origin`},
		{name: "a host that is not ours", method: "GET",
			url: "http://evil.example:7070/health", status: 421,
			body: `"error":"unknown host \"evil.example:7070\"`},
		{name: "the host of a stand goes to the proxy", method: "GET",
			url: "http://orders.localhost:7070/health", status: 404,
			body: "No stand stend-orders"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.url, nil)
			if tt.site != "" {
				req.Header.Set("Sec-Fetch-Site", tt.site)
			}
			a := serve(s.Handler(), req)
			if a.status != tt.status || !strings.Contains(a.body, tt.body) {
				t.Errorf("%s %s: %d %s, want %d with %s", tt.method, tt.url,
					a.status, a.body, tt.status, tt.body)
			}
		})
	}
	req := httptest.NewRequest("GET", "http://localhost/assets/htmx.min.js",
		nil)
	if a := serve(s.Handler(), req); a.header.Get("Cache-Control") !=
		"no-cache" {
		t.Errorf("assets: Cache-Control %q, want no-cache",
			a.header.Get("Cache-Control"))
	}
}

// TestNew_Address: only a loopback address is listened on; any other is
// refused, naming phase 5, before the history is opened.
func TestNew_Address(t *testing.T) {
	refused := []string{"0.0.0.0:7070", ":7070", "192.168.1.5:7070",
		"[::]:7070", "example.com:7070", "localhost.example.com:7070",
		"[2001:db8::1]:7070"}
	for _, addr := range refused {
		home := filepath.Join(t.TempDir(), "home")
		_, err := New(t.Context(), Config{Addr: addr, Home: home,
			Logger: quiet})
		if err == nil || !strings.Contains(err.Error(),
			"not a loopback address") ||
			!strings.Contains(err.Error(), "phase 5") {
			t.Errorf("New(%s): %v, want it refused", addr, err)
		}
		if _, err := os.Stat(home); !os.IsNotExist(err) {
			t.Errorf("New(%s) made the home: %v", addr, err)
		}
	}
	for _, addr := range []string{"127.0.0.1", "nonsense"} {
		_, err := New(t.Context(), Config{Addr: addr, Home: t.TempDir()})
		if err == nil || !strings.Contains(err.Error(), "listen on "+addr) {
			t.Errorf("New(%s): %v, want an error of the address", addr, err)
		}
	}
	if _, err := New(t.Context(), Config{Addr: "127.0.0.1:0"}); err == nil {
		t.Error("New without a home: no error")
	}
	for _, addr := range []string{"127.0.0.1:7070", "127.0.0.9:7070",
		"localhost:7070", "LocalHost:7070", "[::1]:7070"} {
		if err := checkAddr(addr); err != nil {
			t.Errorf("checkAddr(%s): %v", addr, err)
		}
	}

	s := newServer(t, Config{Addr: "localhost:0"})
	if ip := s.Addr().(*net.TCPAddr).IP; !ip.IsLoopback() {
		t.Errorf("localhost:0 listens on %s", ip)
	}
	// A name of a loopback host that resolves to another address, as
	// localhost made to in a hosts file, is refused once it listens:
	// 0.0.0.0 stands for it.
	if ln, err := listen("0.0.0.0:0"); err == nil ||
		!strings.Contains(err.Error(), "not a loopback address") {
		if ln != nil {
			_ = ln.Close()
		}
		t.Errorf("listen(0.0.0.0:0): %v, want it refused", err)
	}
}

// TestServer_LoopbackAddress: a server on a loopback address other than
// 127.0.0.1 answers at the URL it logs.
func TestServer_LoopbackAddress(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.5:0")
	if err != nil {
		t.Skipf("no 127.0.0.5 on this machine: %v", err)
	}
	_ = ln.Close()
	s := newServer(t, Config{Addr: "127.0.0.5:0"})
	start(t, s)
	resp, err := client.Get("http://" + s.Addr().String() + "/health")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /health at %s: %s, want 200", s.Addr(), resp.Status)
	}
}

// TestNew_Agent: the agent needs a worker and a hold after a failure that
// is not negative; refused before the history is opened.
func TestNew_Agent(t *testing.T) {
	for _, tt := range []struct {
		cfg Config
		err string
	}{
		{Config{Agent: true}, "workers 0: want 1 or more"},
		{Config{Agent: true, Workers: 1, HoldOnFailure: -time.Minute},
			"hold on failure -1m0s: want 0 or more"},
	} {
		home := filepath.Join(t.TempDir(), "home")
		tt.cfg.Addr, tt.cfg.Home, tt.cfg.Logger = "127.0.0.1:0", home, quiet
		if _, err := New(t.Context(), tt.cfg); err == nil ||
			err.Error() != tt.err {
			t.Errorf("New: %v, want %q", err, tt.err)
		}
		if _, err := os.Stat(home); !os.IsNotExist(err) {
			t.Errorf("New made the home: %v", err)
		}
	}
	s := newServer(t, Config{Workers: 0})
	if s.agent != nil {
		t.Error("an agent without Config.Agent")
	}
}

// TestServer_Agent: with Config.Agent the server runs the agent, which
// executes the queue: a run of a project that has no manifest now ends
// aborted, saying so.
func TestServer_Agent(t *testing.T) {
	s := newServer(t, Config{Agent: true, Workers: 1,
		Driver: &fakeDriver{}})
	ctx := t.Context()
	dir := t.TempDir()
	p, err := s.store.EnsureProject(ctx, "orders", dir, true)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.store.CreateRun(ctx, history.NewRun{ProjectID: p.ID,
		Dir: dir, Stand: "stend-orders", Trigger: history.TriggerUI})
	if err != nil {
		t.Fatal(err)
	}
	stop := start(t, s)
	var end history.Run
	deadline := time.Now().Add(10 * time.Second)
	for end.Status != history.Aborted && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		if end, err = s.store.Run(ctx, r.ID); err != nil {
			t.Fatal(err)
		}
	}
	want := dir + " has no .stend/stend.yaml now: the agent runs the " +
		"suites of a project on the stand its manifest describes"
	if end.Status != history.Aborted || end.Error != want {
		t.Errorf("run %s %q, want aborted %q", end.Status, end.Error, want)
	}
	stop()
}

// TestNew_PortInUse: a port another process listens on is an error, and
// the history is not opened.
func TestNew_PortInUse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	home := filepath.Join(t.TempDir(), "home")
	_, err = New(t.Context(), Config{Addr: ln.Addr().String(), Home: home})
	if err == nil {
		t.Fatal("New on a port in use: no error")
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("New made the home: %v", err)
	}
}

// TestNew_InterruptsStale: at start the runs whose process gave no
// heartbeat for a minute are interrupted; a live run goes on.
func TestNew_InterruptsStale(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	at := time.Now().Add(-history.StaleAfter - time.Second)
	st, err := history.Open(ctx, home,
		history.WithClock(func() time.Time { return at }))
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.EnsureProject(ctx, "orders", "/src/orders", false)
	if err != nil {
		t.Fatal(err)
	}
	newRun := func(pid int) string {
		r, err := st.CreateRun(ctx, history.NewRun{ProjectID: p.ID,
			Dir: "/src/orders", Trigger: history.TriggerCLI, PID: pid})
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	stale := newRun(4242)
	at = time.Now()
	live := newRun(4343)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	s := newServer(t, Config{Home: home})
	for id, want := range map[string]history.Status{
		stale: history.Interrupted, live: history.Running} {
		r, err := s.store.Run(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if r.Status != want {
			t.Errorf("run %s: %s %q, want %s", id, r.Status, r.Error, want)
		}
	}
}

// TestDispatch_Host: the hosts of the server go to its routes, those of
// the stands to the proxy, and any other is refused with 421: the Host is
// compared in lower case, without its port, brackets and final dot.
func TestDispatch_Host(t *testing.T) {
	var got string
	h := dispatch(
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			got = "routes"
		}),
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			got = "proxy"
		}))
	tests := map[string]string{
		"localhost":               "routes",
		"localhost:7070":          "routes",
		"LocalHost:7070":          "routes",
		"localhost.:7070":         "routes",
		"127.0.0.1":               "routes",
		"127.0.0.1:7070":          "routes",
		"[::1]":                   "routes",
		"[::1]:7070":              "routes",
		"orders.localhost":        "proxy",
		"orders.localhost:7070":   "proxy",
		"Orders.LOCALHOST:7070":   "proxy",
		"b.orders.localhost:7070": "proxy",
		"":                        "421",
		"example.com":             "421",
		"evil.example:7070":       "421",
		"localhost.example.com":   "421",
		"mylocalhost:7070":        "421",
		"127.0.0.2:7070":          "routes",
		"[::ffff:127.0.0.1]:7070": "routes",
		"192.168.1.5:7070":        "421",
		"[::2]:7070":              "421",
	}
	for host, want := range tests {
		got = ""
		req := httptest.NewRequest("GET", "/health", nil)
		req.Host = host
		a := serve(h, req)
		if want != "421" {
			if got != want {
				t.Errorf("host %q went to %q, want %q", host, got, want)
			}
			continue
		}
		var e struct{ Error string }
		err := json.Unmarshal([]byte(a.body), &e)
		if got != "" || a.status != http.StatusMisdirectedRequest ||
			err != nil || !strings.Contains(e.Error, "unknown host") {
			t.Errorf("host %q went to %q: %d %s, want 421 with a JSON error",
				host, got, a.status, a.body)
		}
	}
}

// TestDispatch_CrossOrigin: a request that changes something is refused
// when a page of another origin makes it, the routes of the server and the
// UIs of the stands alike: the stands' pages are of another origin than
// the server, and the server's than a stand. One of the same origin, one a
// person types and one without a browser (curl, hurl) pass. A read of
// another origin passes on the routes, not on a stand, where some reads
// act (TestProxy_CrossOrigin).
func TestDispatch_CrossOrigin(t *testing.T) {
	var reached string
	h := dispatch(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			reached = "routes"
			w.WriteHeader(http.StatusNoContent)
		}),
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			reached = "proxy"
			w.WriteHeader(http.StatusNoContent)
		}))
	tests := []struct {
		name          string
		method        string
		header        map[string]string
		routes, proxy int // the status on the server and on a stand
	}{
		{"another site", "POST",
			map[string]string{"Sec-Fetch-Site": "cross-site"}, 403, 403},
		{"another origin of the same site", "POST",
			map[string]string{"Sec-Fetch-Site": "same-site"}, 403, 403},
		{"a delete of another site", "DELETE",
			map[string]string{"Sec-Fetch-Site": "cross-site"}, 403, 403},
		{"the origin of another site", "POST",
			map[string]string{"Origin": "http://evil.example"}, 403, 403},
		{"the same origin", "POST",
			map[string]string{"Sec-Fetch-Site": "same-origin"}, 204, 204},
		{"typed by a person", "POST",
			map[string]string{"Sec-Fetch-Site": "none"}, 204, 204},
		{"an origin of the same host", "POST",
			map[string]string{"Origin": "http://<host>"}, 204, 204},
		{"without a browser", "POST", nil, 204, 204},
		{"a read of another site", "GET",
			map[string]string{"Sec-Fetch-Site": "cross-site"}, 204, 403},
	}
	for _, host := range []string{"localhost:7070", "orders.localhost:7070"} {
		want := "routes"
		if host != "localhost:7070" {
			want = "proxy"
		}
		for _, tt := range tests {
			t.Run(host+"/"+tt.name, func(t *testing.T) {
				status := tt.routes
				if want == "proxy" {
					status = tt.proxy
				}
				reached = ""
				req := httptest.NewRequest(tt.method,
					"http://"+host+"/api/runs/X/rerun", nil)
				for k, v := range tt.header {
					req.Header.Set(k, strings.ReplaceAll(v, "<host>", host))
				}
				a := serve(h, req)
				if a.status != status {
					t.Errorf("%d %s, want %d", a.status, a.body, status)
				}
				if a.status == 403 {
					if reached != "" {
						t.Errorf("a refused request reached the %s", reached)
					}
					if a.header.Get("Content-Type") != "application/json" ||
						!strings.Contains(a.body, `"error":"a page of `+
							`another origin cannot `) {
						t.Errorf("refusal %q %s, want a JSON error",
							a.header.Get("Content-Type"), a.body)
					}
				} else if reached != want {
					t.Errorf("went to %q, want %q", reached, want)
				}
			})
		}
	}
}

// TestHostname: the name of the host of a request.
func TestHostname(t *testing.T) {
	tests := map[string]string{
		"LocalHost:7070":     "localhost",
		"localhost.":         "localhost",
		"[::1]:7070":         "::1",
		"[::1]":              "::1",
		"::1":                "::1",
		"B.Orders.Localhost": "b.orders.localhost",
		"":                   "",
	}
	for host, want := range tests {
		if got := hostname(host); got != want {
			t.Errorf("hostname(%q) = %q, want %q", host, got, want)
		}
	}
}
