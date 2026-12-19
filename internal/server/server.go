// Package server is stend server: the history of the runs of this machine
// (internal/history) in a browser and through a JSON API. It is the local
// setup: one process on a loopback address, without authentication.
//
// A request goes by its Host before anything else. <project>.localhost and
// <name>.<project>.localhost go to the proxy of the UI of that stand;
// localhost, 127.0.0.1 and [::1] go to the routes of the server; any other
// host is refused with 421, since only a page of another site, whose name
// was made to resolve to this machine, asks for it (DNS rebinding). The
// routes refuse a request that changes something when a page of another
// site makes it (http.CrossOriginProtection).
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/assanoff/skit/app"
	"github.com/assanoff/skit/closer"
	"github.com/assanoff/skit/httpserver"
	"github.com/assanoff/skit/middleware"
	"github.com/assanoff/skit/rest"
	"github.com/assanoff/skit/rest/router"
	"github.com/assanoff/skit/worker"

	"github.com/assanoff/stend/internal/agent"
	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/stand"
	"github.com/assanoff/stend/internal/ui/assets"
	"github.com/assanoff/stend/internal/version"
)

// shutdownTimeout bounds the graceful stop of the server.
const shutdownTimeout = 10 * time.Second

// Config is what a Server is made of.
type Config struct {
	// Addr is the address to listen on, host:port. The host must be a
	// loopback one: 127.0.0.1, [::1] or localhost.
	Addr string
	// Home is stend's home directory, where the history is.
	Home string
	// Retention is how long the files of a run, runs/<id>/, are kept
	// after it ends; 0 keeps them.
	Retention time.Duration
	// Agent tells whether this process executes the queue; GET /health
	// says so.
	Agent bool
	// Workers is how many runs the agent runs at once, each on a stand of
	// its own: 1 or more, with Agent.
	Workers int
	// HoldOnFailure is how long a failed run of the agent holds its stand;
	// 0 holds none.
	HoldOnFailure time.Duration
	// Exe is the stend binary the agent runs as its children; "" is this
	// program.
	Exe string
	// Environ is the environment stend started with: the agent's children
	// get it, and the manifests of the stands are expanded from it. Nil is
	// the environment of this process.
	Environ []string
	// Logger receives the log of the server; nil is slog.Default().
	Logger *slog.Logger
	// Driver finds the services of a stand, for its state; nil is docker
	// compose on this machine.
	Driver environ.Driver
}

// Server is stend server. New makes it listen, Run serves until a signal
// or the end of its context.
type Server struct {
	cfg     Config
	log     *slog.Logger
	store   *history.Store
	agent   *agent.Agent // nil without Config.Agent
	driver  environ.Driver
	stands  stand.Loader // the stands of the projects, as stend up started them
	hub     *hub         // the live events of the pages
	proxy   *proxy       // the UIs of the stands
	ln      net.Listener
	handler http.Handler

	closeOnce sync.Once
	closeErr  error
}

// New returns a Server listening on cfg.Addr with the history of cfg.Home
// open, once it has marked the runs whose process went away interrupted.
// An address that is not a loopback one is refused. Run serves it; a
// Server that is not run must be closed.
func New(ctx context.Context, cfg Config) (*Server, error) {
	if err := checkAddr(cfg.Addr); err != nil {
		return nil, err
	}
	if cfg.Home == "" {
		return nil, errors.New("no home directory of the history")
	}
	if cfg.Retention < 0 {
		return nil, fmt.Errorf("retention %s: want 0 or more", cfg.Retention)
	}
	if cfg.Agent && cfg.Workers < 1 {
		return nil, fmt.Errorf("workers %d: want 1 or more", cfg.Workers)
	}
	if cfg.Agent && cfg.HoldOnFailure < 0 {
		return nil, fmt.Errorf("hold on failure %s: want 0 or more",
			cfg.HoldOnFailure)
	}
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return nil, err
	}
	store, err := history.Open(ctx, cfg.Home)
	if err != nil {
		return nil, errors.Join(err, ln.Close())
	}
	driver := cfg.Driver
	if driver == nil {
		driver = &compose.Driver{Version: version.String()}
	}
	s := &Server{
		cfg:    cfg,
		log:    log,
		store:  store,
		driver: driver,
		stands: stand.Loader{Environ: cfg.Environ, Home: cfg.Home},
		hub:    newHub(store, log),
		ln:     ln,
	}
	s.proxy = newProxy(s)
	if cfg.Agent {
		s.agent, err = agent.New(agent.Config{
			Store:         store,
			Exe:           cfg.Exe,
			Environ:       cfg.Environ,
			Driver:        driver,
			Workers:       cfg.Workers,
			HoldOnFailure: cfg.HoldOnFailure,
			Logger:        log,
		})
		if err != nil {
			return nil, errors.Join(err, s.Close())
		}
	}
	n, err := store.InterruptStale(ctx)
	if err != nil {
		return nil, errors.Join(err, s.Close())
	}
	if n > 0 {
		log.Info("runs whose process went away are interrupted", "runs", n)
	}
	s.handler = middleware.AccessLog(log)(middleware.Panics(log)(
		dispatch(s.routes(), s.proxy)))
	return s, nil
}

// checkAddr returns an error when addr is not host:port of a loopback
// host: the server has no authentication.
func checkAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("listen on %s: not a loopback address: stend server "+
		"has no authentication until phase 5, so it listens only on "+
		"127.0.0.1, [::1] or localhost", addr)
}

// Addr returns the address the server listens on.
func (s *Server) Addr() net.Addr {
	return s.ln.Addr()
}

// Handler returns what the server serves: the routes, the proxy and the
// refusals by the Host of a request.
func (s *Server) Handler() http.Handler {
	return s.handler
}

// Run serves until a signal (SIGINT, SIGTERM) or the end of ctx, along
// with the removal of the files of old runs and the agent, then stops
// gracefully and closes the server. The live events of the pages and the
// requests to the stands end first, so the graceful stop waits on no open
// page; the agent then stops its runs.
func (s *Server) Run(ctx context.Context) error {
	cl := closer.New()
	cl.AddNamed("server", s.Close)
	srv := httpserver.New(httpserver.Config{
		Name:            "stend-server",
		Addr:            s.Addr().String(),
		Logger:          s.log,
		ShutdownTimeout: shutdownTimeout,
	}, s.handler)
	runnables := []worker.Runnable{listening{Server: srv, ln: s.ln}}
	if s.cfg.Retention > 0 {
		r := retention{store: s.store, keep: s.cfg.Retention, now: time.Now,
			log: s.log}
		runnables = append(runnables, r.loop())
	}
	if s.agent != nil {
		runnables = append(runnables, s.agent)
	}
	// Last, so that they stop first.
	runnables = append(runnables, s.proxy, s.hub)
	s.log.Info("stend server listening", "url", "http://"+s.Addr().String(),
		"home", s.cfg.Home, "agent", s.cfg.Agent)
	return app.Run(ctx, app.RunConfig{
		Logger:          s.log,
		ShutdownTimeout: shutdownTimeout,
		Closer:          cl,
	}, runnables...)
}

// Close stops listening, ends the live events and the requests to the
// stands, and closes the history. Run closes the server when it ends;
// calls after the first do nothing.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.hub.close()
		s.proxy.close()
		err := s.ln.Close()
		if errors.Is(err, net.ErrClosed) { // closed by the HTTP server
			err = nil
		}
		s.closeErr = errors.Join(err, s.store.Close())
	})
	return s.closeErr
}

// listening is the HTTP server on the listener New opened.
type listening struct {
	*httpserver.Server
	ln net.Listener
}

// Start serves on the listener until Stop.
func (l listening) Start(context.Context) error {
	return l.Serve(l.ln)
}

// routes returns the routes of the server itself.
func (s *Server) routes() http.Handler {
	r := router.New()
	r.Handle("GET /assets/", http.StripPrefix("/assets/",
		noCache(assets.Handler())))
	r.HandleFunc("GET /health", s.health)
	r.HandleFunc("GET /events", s.serveEvents)
	r.HandleFunc("GET /envs/{id}/", s.openEnv)
	s.apiRoutes(r)
	s.fileRoutes(r)
	s.pageRoutes(r)
	return r
}

// health answers whether this process executes the queue.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	_ = rest.Respond(r.Context(), w, rest.JSON(struct {
		Agent bool `json:"agent"`
	}{s.cfg.Agent}))
}

// noCache makes the browser revalidate the embedded assets, which have no
// time or ETag to cache them by: a page after a new build of stend would
// otherwise run its old scripts.
func noCache(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		h.ServeHTTP(w, r)
	})
}

// dispatch sends a request by its Host: the hosts of the server to routes,
// which refuse the changes a page of another site asks for, the hosts of
// the stands, <project>.localhost and <name>.<project>.localhost, to
// proxy, and any other host away with 421.
func dispatch(routes, proxy http.Handler) http.Handler {
	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(crossOrigin))
	routes = cop.Handler(routes)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch h := hostname(r.Host); {
		case h == "localhost" || h == "127.0.0.1" || h == "::1":
			routes.ServeHTTP(w, r)
		case strings.HasSuffix(h, ".localhost"):
			proxy.ServeHTTP(w, r)
		default:
			writeError(w, r, http.StatusMisdirectedRequest, fmt.Sprintf(
				"unknown host %q: stend server answers at localhost, "+
					"127.0.0.1 and [::1], and the UI of a stand at "+
					"<project>.localhost", r.Host))
		}
	})
}

// crossOrigin refuses a request that changes something, which a page of
// another site made.
func crossOrigin(w http.ResponseWriter, r *http.Request) {
	writeError(w, r, http.StatusForbidden, "a page of another site cannot "+
		"change the history of stend server")
}

// hostname returns the name of the host of a request, as host names
// compare: in lower case, without the port, the brackets of an IPv6
// address and a final dot.
func hostname(host string) string {
	h := strings.ToLower(host)
	if name, _, err := net.SplitHostPort(h); err == nil {
		h = name
	} else {
		h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	}
	return strings.TrimSuffix(h, ".")
}

// writeError answers r with status and a JSON error saying msg.
func writeError(w http.ResponseWriter, r *http.Request, status int,
	msg string) {
	_ = rest.Respond(r.Context(), w, rest.JSONStatus(struct {
		Error string `json:"error"`
	}{msg}, status))
}
