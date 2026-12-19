package server

// The proxy of the UIs of the stands. The UI of a stand is that of its
// sidecar, whose pages link to each other by absolute paths, so it is
// served at a host of its own rather than below a path of the server:
// <project>.localhost is the default stand of a project, and
// <name>.<project>.localhost its copy name. Browsers resolve every name
// below localhost to the loopback address by themselves (Safari may not).
//
// A request goes to the port the sidecar publishes on this machine with its
// method, path, query, body and Host untouched, and X-Forwarded-For, -Host
// and -Proto set; the answer comes back as the sidecar writes it, so its
// live pages (SSE) and its htmx requests work through the proxy. The
// sidecar of a stand is looked up in the history and through
// internal/stand, then used for targetTTL. A stand that is not up, or that
// cannot be reached, answers a page that says so, with its hold and the
// command that starts it, and loads again until the UI answers.

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/manifest"
)

const (
	// proxyDomain ends the host names of the UIs of the stands.
	proxyDomain = ".localhost"
	// targetTTL is how long the proxy uses the sidecar it found for a
	// stand, or the reason it found none, before it looks it up again.
	targetTTL = 5 * time.Second
	// pageRefresh is how often, in seconds, the page about a stand whose UI
	// cannot be shown loads again.
	pageRefresh = 5
)

// standOfHost returns the environ ID of the stand whose UI is at the host
// name h, as hostname returns it: stend-<project> for <project>.localhost
// and stend-<project>_<name> for <name>.<project>.localhost. ok is false
// for a name of another form, or with a project or a copy name that no
// stand can have.
func standOfHost(h string) (id string, ok bool) {
	rest, ok := strings.CutSuffix(h, proxyDomain)
	if !ok {
		return "", false
	}
	name, project, isCopy := strings.Cut(rest, ".")
	if !isCopy {
		name, project = "", name
	}
	if manifest.CheckProjectName(project) != nil ||
		environ.CheckName(name) != nil {
		return "", false
	}
	id = environ.IDPrefix + project
	if name != "" {
		id += "_" + name
	}
	return id, true
}

// standHost returns the host name of the UI of the stand id, an environ ID:
// <project>.localhost or <name>.<project>.localhost. ok is false for an id
// that is not one of a stand.
func standHost(id string) (host string, ok bool) {
	rest, ok := strings.CutPrefix(id, environ.IDPrefix)
	if !ok {
		return "", false
	}
	project, name, _ := strings.Cut(rest, "_")
	host = project + proxyDomain
	if name != "" {
		host = name + "." + host
	}
	if back, ok := standOfHost(host); !ok || back != id {
		return "", false
	}
	return host, true
}

// proxy serves the UIs of the stands at their hosts. It is a runnable of
// the server: when the server stops, the requests it proxies end, so that
// an open page of a stand does not hold the graceful stop.
type proxy struct {
	srv       *Server
	log       *slog.Logger
	now       func() time.Time
	transport *http.Transport
	ctx       context.Context // ends when the server stops
	stop      context.CancelFunc

	mu      sync.Mutex
	targets map[string]*target // by stand id
}

// target is what the proxy found for a stand: its environment in the
// history and the URL of its sidecar, or why it has none.
type target struct {
	found chan struct{} // closed once the fields below are set
	at    time.Time     // when it was found
	env   history.Env
	url   string
	rp    *httputil.ReverseProxy // nil with err
	err   error
}

// newProxy returns the proxy of the stands of srv.
func newProxy(srv *Server) *proxy {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil // the sidecars are on this machine
	ctx, stop := context.WithCancel(context.Background())
	return &proxy{
		srv:       srv,
		log:       srv.log,
		now:       time.Now,
		transport: tr,
		ctx:       ctx,
		stop:      stop,
		targets:   map[string]*target{},
	}
}

// Name names the proxy among the runnables of the server.
func (p *proxy) Name() string {
	return "proxy"
}

// Start waits for the server to stop.
func (p *proxy) Start(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

// Stop ends the requests the proxy serves.
func (p *proxy) Stop(context.Context) error {
	p.close()
	return nil
}

// close ends the requests the proxy serves, and those to come, and closes
// its idle connections to the sidecars.
func (p *proxy) close() {
	p.stop()
	p.transport.CloseIdleConnections()
}

// ServeHTTP sends r to the sidecar of the stand of its host, or answers
// why it cannot.
func (p *proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id, ok := standOfHost(hostname(r.Host))
	if !ok {
		writeError(w, r, http.StatusMisdirectedRequest, fmt.Sprintf(
			"unknown host %q: the UI of a stand is at <project>.localhost, "+
				"and that of its copy at <name>.<project>.localhost", r.Host))
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stopped := context.AfterFunc(p.ctx, cancel)
	defer stopped()
	r = r.WithContext(ctx)
	t, err := p.target(ctx, id)
	switch {
	case err != nil || ctx.Err() != nil || p.ctx.Err() != nil:
		p.ended(w, r, id)
	case t.err != nil:
		p.page(w, r, id, t.env, t.err)
	default:
		t.rp.ServeHTTP(w, r)
	}
}

// target returns the target of the stand id: the one found less than
// targetTTL ago, the one being found, which it waits for, or a new one.
// The error is that of ctx, which ended while it waited.
func (p *proxy) target(ctx context.Context, id string) (*target, error) {
	p.mu.Lock()
	t := p.targets[id]
	isNew := t == nil || t.stale(p.now())
	if isNew {
		p.prune()
		t = &target{found: make(chan struct{})}
		p.targets[id] = t
	}
	p.mu.Unlock()
	if isNew {
		p.find(id, t)
	}
	select {
	case <-t.found:
		return t, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// stale tells whether t was found targetTTL or longer before now; a target
// being found is not stale.
func (t *target) stale(now time.Time) bool {
	select {
	case <-t.found:
		return now.Sub(t.at) >= targetTTL
	default:
		return false
	}
}

// prune forgets the targets that are stale, so that the hosts asked for
// once do not stay; p.mu is held.
func (p *proxy) prune() {
	now := p.now()
	for id, t := range p.targets {
		if t.stale(now) {
			delete(p.targets, id)
		}
	}
}

// forget forgets the target t of the stand id, unless another took its
// place, so that the next request looks the stand up again.
func (p *proxy) forget(id string, t *target) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.targets[id] == t {
		delete(p.targets, id)
	}
}

// find finds the target t of the stand id: its environment in the history
// and the sidecar of its stand. The lookup is bounded by stateTimeout and
// the stop of the server, not by the request that started it: others wait
// for it too.
func (p *proxy) find(id string, t *target) {
	defer close(t.found)
	ctx, cancel := context.WithTimeout(p.ctx, stateTimeout)
	defer cancel()
	t.env, t.err = p.srv.findEnv(ctx, id)
	if t.err == nil {
		t.url, t.err = p.srv.sidecar(ctx, t.env)
	}
	if t.err == nil {
		t.rp, t.err = p.reverseProxy(id, t)
	}
	t.at = p.now()
}

// reverseProxy returns the reverse proxy to the sidecar of the target t of
// the stand id, at t.url.
func (p *proxy) reverseProxy(id string, t *target) (*httputil.ReverseProxy,
	error) {
	u, err := url.Parse(t.url)
	if err != nil {
		return nil, fmt.Errorf("the URL of the sidecar of the stand %s: %w",
			id, err)
	}
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(u)
			pr.Out.Host = pr.In.Host // the sidecar sees the browser's host
			pr.SetXForwarded()
		},
		Transport:     p.transport,
		FlushInterval: -1, // the sidecar's live pages: every write at once
		ErrorLog:      slog.NewLogLogger(p.log.Handler(), slog.LevelWarn),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request,
			err error) {
			p.failed(w, r, id, t, err)
		},
	}, nil
}

// failed answers r, which the sidecar of the target t of the stand id did
// not answer with err: the stand may have gone down, or its sidecar moved
// to another port, since t was found. t is forgotten, and the page says
// what a new lookup finds.
func (p *proxy) failed(w http.ResponseWriter, r *http.Request, id string,
	t *target, err error) {
	switch {
	case p.ctx.Err() != nil:
		p.ended(w, r, id)
		return
	case r.Context().Err() != nil: // the browser went away
		return
	}
	p.forget(id, t)
	fresh, ctxErr := p.target(r.Context(), id)
	if ctxErr != nil {
		p.ended(w, r, id)
		return
	}
	cause := fresh.err
	if cause == nil {
		cause = noAnswer{id: id, url: fresh.url, err: err}
	}
	p.page(w, r, id, fresh.env, cause)
}

// noAnswer is a sidecar that is found but does not answer.
type noAnswer struct {
	id, url string
	err     error
}

func (e noAnswer) Error() string {
	return fmt.Sprintf("the sidecar of the stand %s does not answer at %s: "+
		"%v", e.id, e.url, e.err)
}

func (e noAnswer) Unwrap() error { return e.err }

// ended answers r, which ended before the proxy could serve it: the server
// stops, or the browser went away and reads no answer.
func (p *proxy) ended(w http.ResponseWriter, r *http.Request, id string) {
	if p.ctx.Err() == nil {
		return
	}
	p.write(w, r, http.StatusServiceUnavailable, standPageData{
		State:   "stopping",
		Title:   "stend server is stopping",
		Message: "the UI of the stand " + id + " is back once it runs again",
	})
}

// page answers r with the page of the stand id, whose UI cannot be shown
// for err, with env its environment in the history.
func (p *proxy) page(w http.ResponseWriter, r *http.Request, id string,
	env history.Env, err error) {
	if errors.Is(err, history.ErrNotFound) {
		p.write(w, r, http.StatusNotFound, standPageData{
			State: "unknown",
			Title: "No stand " + id,
			Message: "stend server knows no stand " + id + ": a stand is " +
				"known once stend suite has run on it, in a project with " +
				".stend/stend.yaml",
		})
		return
	}
	d := standPageData{State: stateOf(err), Message: err.Error()}
	status := http.StatusBadGateway
	var na noAnswer
	switch {
	case errors.As(err, &na):
		d.Title = id + " does not answer"
	case d.State == stateDown:
		status = http.StatusServiceUnavailable
		d.Title = id + " is not up"
		d.Start = upCommand(env)
	case d.State == stateForeign:
		status = http.StatusServiceUnavailable
		d.Title = id + " is the stand of another checkout"
	default:
		d.Title = "The UI of " + id + " cannot be shown"
	}
	hold, held, holdErr := p.srv.store.Held(r.Context(), id, time.Now())
	if holdErr != nil {
		p.log.ErrorContext(r.Context(), "stend server: the hold of a stand",
			"stand", id, "error", holdErr)
	}
	if held {
		d.Hold = &standPageHold{
			ISO:     hold.Until.UTC().Format(time.RFC3339),
			At:      clock(hold.Until),
			By:      holder(hold.By),
			Release: "stend env hold " + id + " --release",
		}
	}
	p.write(w, r, status, d)
}

// upCommand returns the command that starts the stand of the environment
// env: stend -C <dir> up [--name N].
func upCommand(env history.Env) string {
	cmd := "stend -C " + shellWord(env.Dir) + " up"
	if env.Name != "" {
		cmd += " --name " + env.Name
	}
	return cmd
}

// plainWord is a word a shell reads as it is.
var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellWord returns s as one word of a shell command: as it is, or quoted.
func shellWord(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// write answers r with status and the stand page of d.
func (p *proxy) write(w http.ResponseWriter, r *http.Request, status int,
	d standPageData) {
	d.Refresh = pageRefresh
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if err := standPage.Execute(w, d); err != nil {
		p.log.ErrorContext(r.Context(), "stend server: the page of a stand",
			"error", err)
	}
}

// standPageData is what the page of a stand says.
type standPageData struct {
	State   string // the state of the stand (see envJSON), or unknown
	Title   string
	Message string         // why its UI cannot be shown
	Hold    *standPageHold // nil: not held
	Start   string         // the command that starts it, when it is not up
	Refresh int            // seconds before the page loads again
}

// standPageHold is the hold of a stand on its page.
type standPageHold struct {
	ISO     string // the end, for scripts
	At      string // the end, for a person
	By      string // who holds it
	Release string // the command that ends it
}

// standPage is the page of a stand whose UI cannot be shown. It is on the
// host of the stand, where /assets/ would be the sidecar's: it has its
// own style.
var standPage = template.Must(template.New("stand").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="refresh" content="{{.Refresh}}">
<title>{{.Title}}</title>
<style>
body { font: 16px/1.5 system-ui, sans-serif; color: #1f2328;
  max-width: 48rem; margin: 3rem auto; padding: 0 1rem; }
code, pre { font-family: ui-monospace, monospace; }
pre { background: #f3f4f6; padding: .75rem 1rem; border-radius: .375rem;
  overflow-x: auto; }
.note { color: #6b7280; }
</style>
</head>
<body>
<main class="stand-page is-{{.State}}">
<h1>{{.Title}}</h1>
<p class="stand-message">{{.Message}}</p>
{{- with .Hold}}
<p class="stand-hold">It is held until <time datetime="{{.ISO}}">{{.At}}</time>
by {{.By}}: the agent runs nothing on it until then;
<code>{{.Release}}</code> ends the hold.</p>
{{- end}}
{{- with .Start}}
<p>This command starts it:</p>
<pre class="stand-start"><code>{{.}}</code></pre>
{{- end}}
<p class="note">This page loads again every {{.Refresh}} seconds, and shows
the UI of the stand once it answers.</p>
</main>
</body>
</html>
`))

// openEnv redirects to the UI of the environment {id} through the proxy:
// to the host of its stand on the port of the request, with the path below
// /envs/{id} and the query.
func (s *Server) openEnv(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	host, ok := standHost(id)
	if !ok {
		http.Error(w, "no stand "+id+" in the history", http.StatusNotFound)
		return
	}
	if _, err := s.findEnv(r.Context(), id); err != nil {
		if errors.Is(err, history.ErrNotFound) {
			http.Error(w, "no stand "+id+" in the history",
				http.StatusNotFound)
			return
		}
		s.log.ErrorContext(r.Context(), "stend server", "path", r.URL.Path,
			"error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if _, port, err := net.SplitHostPort(r.Host); err == nil {
		host = net.JoinHostPort(host, port)
	}
	to := "http://" + host + strings.TrimPrefix(r.URL.EscapedPath(),
		"/envs/"+id)
	if r.URL.RawQuery != "" {
		to += "?" + r.URL.RawQuery
	}
	http.Redirect(w, r, to, http.StatusFound)
}
