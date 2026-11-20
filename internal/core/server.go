package core

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/assanoff/skit/app"
	"github.com/assanoff/skit/closer"
	"github.com/assanoff/skit/httpserver"
	"github.com/assanoff/skit/middleware"
	"github.com/assanoff/skit/rest"
	"github.com/assanoff/skit/rest/router"
	"github.com/assanoff/skit/worker"

	"github.com/assanoff/stend/internal/ui/apidocs"
	"github.com/assanoff/stend/internal/ui/assets"
	"github.com/assanoff/stend/internal/ui/shell"
	"github.com/assanoff/stend/internal/version"
)

// SkitModule is a plugin built on skit rest/router: it registers its own routes
// through the transport seam `handle func(string, http.Handler)` (a
// "METHOD /pattern" pattern plus a plain http.Handler), using full paths
// (`/api/{name}/…`). The seam is a plain function type, so the module depends
// only on net/http and does not import router; the core wraps
// `(*router.Router).Handle`. The name `Install` follows the skit convention
// ("feature's Install owns its registration"). Every plugin is a SkitModule.
type SkitModule interface {
	Install(handle func(pattern string, h http.Handler))
}

// Server is the main stend HTTP server.
type Server struct {
	registry    *Registry
	config      *Config
	log         *slog.Logger
	skitModules []SkitModule
}

// NewServer creates a new server. log is the skit logger: main also sets it as
// the default slog, and the transport middleware (recover/access log) uses it.
func NewServer(config *Config, log *slog.Logger) *Server {
	return &Server{
		registry: NewRegistry(),
		config:   config,
		log:      log,
	}
}

// RegisterPlugin registers and initializes a plugin.
func (s *Server) RegisterPlugin(plugin Plugin, enabled bool, config map[string]any) error {
	if !enabled {
		slog.Info("Plugin is disabled", "plugin", plugin.DisplayName())
		return nil
	}

	pluginConfig := PluginConfig{
		Enabled: enabled,
		Config:  config,
	}

	if err := plugin.Initialize(pluginConfig); err != nil {
		return fmt.Errorf("failed to initialize plugin %s: %w", plugin.Name(), err)
	}

	if err := s.registry.Register(plugin); err != nil {
		return err
	}

	// Plugins register their routes on the skit router (in buildHandler) via Install.
	if sm, ok := plugin.(SkitModule); ok {
		s.skitModules = append(s.skitModules, sm)
		slog.Info("Plugin registered successfully",
			"plugin", plugin.DisplayName(),
			"routes", "/api/"+plugin.Name(),
			"router", "skit",
		)
		return nil
	}

	slog.Warn("Plugin registers no HTTP routes", "plugin", plugin.DisplayName())
	return nil
}

// buildHandler builds the root http.Handler entirely on skit rest/router:
// service routes, embedded assets and all plugins (via Install). Unmatched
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
	r.Use(middleware.AccessLog(s.log), middleware.Panics(s.log))

	// Static files from the embedded (//go:embed) FS — single binary, no CDN.
	// no-cache: the browser caches embedded files without Last-Modified/ETag
	// heuristically, so after a stend rebuild it served stale JS/CSS ("nothing
	// works" on a freshly built page). Force revalidation (a local tool —
	// traffic is cheap, freshness matters more).
	r.Handle("GET /assets/", http.StripPrefix("/assets/", noCacheAssets(assets.Handler())))

	// Port root → the main UI: the first item of the shared navigation
	// (shell.DefaultNav is the source of truth, MockServer). Falls back to the
	// API docs page. `{$}` matches only "/".
	r.HandleFunc("GET /{$}", func(w http.ResponseWriter, req *http.Request) {
		target := "/api/docs"
		if nav := shell.DefaultNav(); len(nav) > 0 {
			target = nav[0].Href
		}
		http.Redirect(w, req, target, http.StatusFound)
	})

	// Plugin list
	r.HandleFunc("GET /api/plugins", func(w http.ResponseWriter, req *http.Request) {
		plugins := s.registry.List()
		_ = rest.Respond(req.Context(), w, rest.JSON(map[string]any{
			"plugins": plugins,
			"count":   len(plugins),
		}))
	})

	// Health check across all plugins
	r.HandleFunc("GET /api/health", func(w http.ResponseWriter, req *http.Request) {
		plugins := s.registry.List()
		allHealthy := true
		unhealthyPlugins := []string{}
		for _, p := range plugins {
			if !p.Healthy {
				allHealthy = false
				unhealthyPlugins = append(unhealthyPlugins, p.Name)
			}
		}
		status := http.StatusOK
		if !allHealthy {
			status = http.StatusServiceUnavailable
		}
		_ = rest.Respond(req.Context(), w, rest.JSONStatus(map[string]any{
			"status":            allHealthy,
			"plugins":           plugins,
			"unhealthy_plugins": unhealthyPlugins,
		}, status))
	})

	// Server info
	r.HandleFunc("GET /api/info", func(w http.ResponseWriter, req *http.Request) {
		_ = rest.Respond(req.Context(), w, rest.JSON(map[string]any{
			"name":          "stend",
			"version":       version.String(),
			"plugins_count": s.registry.Count(),
		}))
	})

	// Sleep endpoint for pauses in tests
	r.HandleFunc("GET /api/sleep", func(w http.ResponseWriter, req *http.Request) {
		seconds, err := strconv.Atoi(req.URL.Query().Get("pause"))
		if err != nil || seconds < 0 {
			_ = rest.Respond(req.Context(), w, rest.JSONStatus(map[string]any{
				"error": "invalid pause parameter, expected positive integer",
			}, http.StatusBadRequest))
			return
		}
		time.Sleep(time.Duration(seconds) * time.Second)
		_ = rest.Respond(req.Context(), w, rest.JSON(map[string]any{
			"slept_seconds": seconds,
			"status":        "ok",
		}))
	})

	// API docs page: collect doc metadata from registry modules that implement
	// apidocs.Documented and render a single page (templ).
	r.HandleFunc("GET /api/docs", func(w http.ResponseWriter, req *http.Request) {
		var groups []apidocs.Group
		for _, p := range s.registry.GetAll() {
			if d, ok := p.(apidocs.Documented); ok {
				groups = append(groups, d.APIDoc())
			}
		}
		sort.Slice(groups, func(i, j int) bool { return groups[i].Title < groups[j].Title })
		w.Header().Set("Content-Type", "text/html; charset=UTF-8")
		_ = apidocs.Page(groups, version.String(), ":"+strconv.Itoa(s.config.Port)).Render(req.Context(), w)
	})

	// Plugin routes (/api/{name}/…) via the transport seam.
	for _, m := range s.skitModules {
		m.Install(func(pattern string, h http.Handler) { r.Handle(pattern, h) })
	}

	return r
}

// Run starts the server on skit: an HTTP server (skit rest/router as the
// http.Handler) managed by skit httpserver + app.Run (signals, supervisor,
// graceful shutdown). Plugins are closed via closer (LIFO). Blocks until a
// signal.
func (s *Server) Run(ctx context.Context) error {
	slogger := s.log

	// Plugin resources are released on graceful shutdown (LIFO via closer).
	closer.AddNamed("plugins", func() error { return s.registry.CloseAll() })

	// Log the registered plugins
	for _, plugin := range s.registry.List() {
		slog.Info("Plugin loaded",
			"name", plugin.DisplayName,
			"api", "/api/"+plugin.Name,
			"has_ui", plugin.HasUI,
			"healthy", plugin.Healthy,
		)
	}

	slog.Info("Starting stend server",
		"port", s.config.Port,
		"plugins", s.registry.Count(),
	)

	srv := httpserver.New(httpserver.Config{
		Name:            "stend",
		Addr:            ":" + strconv.Itoa(s.config.Port),
		Logger:          slogger,
		ShutdownTimeout: 10 * time.Second,
	}, s.buildHandler())

	return app.Run(ctx, app.RunConfig{
		Logger:          slogger,
		ShutdownTimeout: 10 * time.Second,
	}, s.runnables(srv)...)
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
	registry *Registry
}

func (streams) Name() string { return "streams" }

// Start waits for the shutdown.
func (streams) Start(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

// Stop ends the streams of every plugin holding some.
func (s streams) Stop(context.Context) error {
	for _, p := range s.registry.GetAll() {
		if c, ok := p.(StreamCloser); ok {
			c.CloseStreams()
		}
	}
	return nil
}

// noCacheAssets forces the browser to revalidate static files (embedded files
// without Last-Modified/ETag are otherwise cached heuristically → stale JS/CSS
// after a stend rebuild).
func noCacheAssets(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		h.ServeHTTP(w, r)
	})
}
