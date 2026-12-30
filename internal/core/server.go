package core

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/assanoff/skit/app"
	"github.com/assanoff/skit/closer"
	"github.com/assanoff/skit/httpserver"
	"github.com/assanoff/skit/middleware"
	"github.com/assanoff/skit/rest"
	"github.com/assanoff/skit/rest/router"
	"github.com/assanoff/skit/worker"

	"github.com/assanoff/stend/internal/origin"
	"github.com/assanoff/stend/internal/ui/apidocs"
	"github.com/assanoff/stend/internal/ui/assets"
	"github.com/assanoff/stend/internal/ui/shell"
	"github.com/assanoff/stend/internal/version"
)

// shutdownTimeout bounds a graceful stop.
const shutdownTimeout = 10 * time.Second

// Server is the main stend HTTP server.
type Server struct {
	registry *registry
	config   *Config
	log      *slog.Logger
}

// NewServer creates a new server. log is the skit logger: main also sets it as
// the default slog, and the transport middleware (recover/access log) uses it.
func NewServer(config *Config, log *slog.Logger) *Server {
	return &Server{
		registry: newRegistry(log),
		config:   config,
		log:      log,
	}
}

// RegisterPlugin initializes plugin with config and adds it to the server,
// which installs its routes when it runs.
func (s *Server) RegisterPlugin(plugin Plugin, config map[string]any) error {
	if err := plugin.Initialize(PluginConfig{Config: config}); err != nil {
		return fmt.Errorf("initialize plugin %s: %w", plugin.Name(), err)
	}

	if err := s.registry.register(plugin); err != nil {
		return err
	}
	s.log.Info("Plugin registered successfully",
		"plugin", plugin.DisplayName(),
		"routes", "/api/"+plugin.Name(),
		"router", "skit",
	)
	return nil
}

// buildHandler builds the root http.Handler entirely on skit rest/router:
// service routes, embedded assets and all plugins (Plugin.Install). Unmatched
// paths are served by the standard ServeMux (404).
func (s *Server) buildHandler() http.Handler {
	r := router.New()

	// Transport middleware for every route (admin/API :port) via skit:
	//   - AccessLog outside → writes a line for every request, including one
	//     that panicked (the 500 status is already set by recover below);
	//   - Panics inside → catches a handler panic, logs the stack, returns 500.
	// Use order is outermost-first. skit provides no gzip: the admin API returns
	// small JSON, and the mock engine (:8080) keeps its own gzip logic in its
	// own chain — a separate http.Server that this chain does not touch.
	r.Use(middleware.AccessLog(s.log), middleware.Panics(s.log),
		s.knownHost, ownOrigin)

	r.Handle("GET /assets/", http.StripPrefix("/assets/", assets.Handler()))
	r.HandleFunc("GET /{$}", redirectToUI)
	r.HandleFunc("GET /api/plugins", s.pluginList)
	r.HandleFunc("GET /api/health", s.health)
	r.HandleFunc("GET /api/info", s.info)
	r.HandleFunc("GET /api/sleep", sleep)
	r.HandleFunc("GET /api/docs", s.docs)
	for _, p := range s.registry.all() {
		p.Install(func(pattern string, h http.Handler) { r.Handle(pattern, h) })
	}
	return r
}

// knownHost returns h, which refuses with 421 a request to a host name that a
// public site may have, unless the config allows it. ownOrigin takes a page of
// such a site for one of stend when the site points its name at this machine.
func (s *Server) knownHost(h http.Handler) http.Handler {
	allowed := map[string]bool{}
	for _, name := range s.config.AllowHosts {
		allowed[origin.Hostname(strings.TrimSpace(name))] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := origin.Hostname(r.Host)
		if !origin.PrivateHost(r.Host) && !allowed[name] {
			RespondError(w, r, http.StatusMisdirectedRequest, fmt.Sprintf(
				"unknown host %q: if it is a name of this stend, allow it with "+
					"stend serve --allow-host %s or STEND_ALLOW_HOST", name, name))
			return
		}
		h.ServeHTTP(w, r)
	})
}

// ownOrigin returns h, which refuses with 403 any request that a page of
// another origin makes, but a link opened in a tab. Reads too: some of them
// run tests.
func ownOrigin(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin.Foreign(r) {
			RespondError(w, r, http.StatusForbidden,
				"a page of another origin cannot use stend, only open it in a tab")
			return
		}
		h.ServeHTTP(w, r)
	})
}

// redirectToUI sends the root of the port to the main UI: the first item of
// the shared navigation.
func redirectToUI(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, shell.DefaultNav()[0].Href, http.StatusFound)
}

// pluginList answers with the plugins and their health.
func (s *Server) pluginList(w http.ResponseWriter, r *http.Request) {
	plugins := s.registry.list()
	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]any{
		"plugins": plugins,
		"count":   len(plugins),
	}))
}

// health answers 200 when every plugin is healthy, else 503.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	plugins := s.registry.list()
	status := http.StatusOK
	unhealthy := []string{} // an empty list is [] in the answer
	for _, p := range plugins {
		if !p.Healthy {
			status = http.StatusServiceUnavailable
			unhealthy = append(unhealthy, p.Name)
		}
	}
	_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]any{
		"status":            len(unhealthy) == 0,
		"plugins":           plugins,
		"unhealthy_plugins": unhealthy,
	}, status))
}

// info answers with the version of stend.
func (s *Server) info(w http.ResponseWriter, r *http.Request) {
	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]any{
		"name":          "stend",
		"version":       version.String(),
		"plugins_count": len(s.registry.all()),
	}))
}

// sleep answers after ?pause= seconds: a pause in a test.
func sleep(w http.ResponseWriter, r *http.Request) {
	seconds, err := strconv.Atoi(r.URL.Query().Get("pause"))
	if err != nil || seconds < 0 {
		RespondError(w, r, http.StatusBadRequest,
			"invalid pause parameter, expected positive integer")
		return
	}
	select {
	case <-time.After(time.Duration(seconds) * time.Second):
	case <-r.Context().Done():
		return
	}
	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]any{
		"slept_seconds": seconds,
		"status":        "ok",
	}))
}

// docs renders the API docs page: the routes of the plugins that document
// them (apidocs.Documented).
func (s *Server) docs(w http.ResponseWriter, r *http.Request) {
	var groups []apidocs.Group
	for _, p := range s.registry.all() {
		if d, ok := p.(apidocs.Documented); ok {
			groups = append(groups, d.APIDoc())
		}
	}
	slices.SortFunc(groups, func(a, b apidocs.Group) int {
		return cmp.Compare(a.Title, b.Title)
	})
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_ = apidocs.Page(groups, version.String(), ":"+strconv.Itoa(s.config.Port)).Render(r.Context(), w)
}

// RespondError answers with status and {"error": msg}, the error answer of the
// core and of the plugins.
func RespondError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": msg}, status))
}

// Run starts the server on skit: an HTTP server (skit rest/router as the
// http.Handler) managed by skit httpserver + app.Run (signals, supervisor,
// graceful shutdown). Plugins are closed via closer (LIFO). Blocks until a
// signal.
func (s *Server) Run(ctx context.Context) error {
	closer.AddNamed("plugins", s.registry.closeAll)

	plugins := s.registry.list()
	for _, plugin := range plugins {
		s.log.Info("Plugin loaded",
			"name", plugin.DisplayName,
			"api", "/api/"+plugin.Name,
			"has_ui", plugin.HasUI,
			"healthy", plugin.Healthy,
		)
	}

	s.log.Info("Starting stend server",
		"port", s.config.Port,
		"plugins", len(plugins),
	)

	return app.Run(ctx, app.RunConfig{
		Logger:          s.log,
		ShutdownTimeout: shutdownTimeout,
	}, s.runnables(s.httpServer())...)
}

// httpServer returns the server of the API and the UI, at the address of the
// configuration. It does not listen yet.
func (s *Server) httpServer() *httpserver.Server {
	return httpserver.New(httpserver.Config{
		Name:            "stend",
		Addr:            net.JoinHostPort(s.config.Host, strconv.Itoa(s.config.Port)),
		Logger:          s.log,
		ShutdownTimeout: shutdownTimeout,
	}, s.buildHandler())
}

// runnables are what app.Run supervises: the HTTP server srv and the streams of
// the plugins. They stop in reverse order, so the streams end first and the
// server drains no open stream.
func (s *Server) runnables(srv worker.Runnable) []worker.Runnable {
	return []worker.Runnable{srv, streams{registry: s.registry}}
}

// StreamCloser is a plugin holding long-lived streams (SSE pages that follow it):
// CloseStreams ends them. Without it a graceful stop would wait the whole
// ShutdownTimeout for every open page.
type StreamCloser interface {
	CloseStreams()
}

// streams ends the streams of the plugins on shutdown (StreamCloser).
type streams struct {
	registry *registry
}

func (streams) Name() string { return "streams" }

// Start waits for the shutdown.
func (streams) Start(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

// Stop ends the streams of every plugin holding some.
func (s streams) Stop(context.Context) error {
	for _, p := range s.registry.all() {
		if c, ok := p.(StreamCloser); ok {
			c.CloseStreams()
		}
	}
	return nil
}
