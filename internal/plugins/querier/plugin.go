package querier

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/assanoff/skit/dbx"

	"github.com/assanoff/stend/internal/core"
)

// Plugin implements the PostgreSQL plugin.
type Plugin struct {
	db *dbx.DB
}

// New creates a Querier plugin on top of the shared Postgres pool
// (skit dbx/sqlx over pgx) obtained from deps.
func New(db *dbx.DB) *Plugin {
	return &Plugin{db: db}
}

// Name returns the plugin name
func (p *Plugin) Name() string {
	return "querier"
}

// DisplayName returns the display name
func (p *Plugin) DisplayName() string {
	return "SQL Querier"
}

// Description returns the plugin description
func (p *Plugin) Description() string {
	return "Execute SQL queries and manage PostgreSQL database"
}

// Icon returns the plugin icon
func (p *Plugin) Icon() string {
	return "🗄️"
}

// Initialize initialises the plugin; the DB connection comes from the shared deps.
func (p *Plugin) Initialize(_ core.PluginConfig) error {
	if p.db == nil {
		return fmt.Errorf("querier: database connection is required")
	}
	slog.Info("Querier plugin initialized successfully")
	return nil
}

// Install registers routes with full paths via the transport seam (without importing the router).
func (p *Plugin) Install(handle func(pattern string, h http.Handler)) {
	module := &Module{db: p.db}

	// Unified contract: a single path, with the method chosen by semantics.
	// QUERY ("GET with a body") reads; POST mutates. Dispatch is by operation.
	handle("QUERY /api/querier", http.HandlerFunc(module.queryUnifiedHandler))
	handle("POST /api/querier", http.HandlerFunc(module.postUnifiedHandler))

	// UI module: the page plus htmx fragments. GET /api/querier does not clash
	// with QUERY/POST (different methods). run/preview build SQL with the same
	// builders and render HTML instead of JSON.
	handle("GET /api/querier", http.HandlerFunc(module.pageHandler))
	handle("POST /api/querier/ui/run", uiHandle(module.runFragment))
	handle("POST /api/querier/ui/preview", uiHandle(module.previewFragment))
}

// HasUI reports whether the plugin has a UI
func (p *Plugin) HasUI() bool {
	return true
}

// UIPath returns the path of the querier UI page (GET /api/querier).
func (p *Plugin) UIPath() string {
	return "/api/querier"
}

// HealthCheck checks the plugin health
func (p *Plugin) HealthCheck() error {
	if p.db == nil {
		return fmt.Errorf("database connection not initialized")
	}

	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()

	if err := p.db.PingContext(ctx); err != nil {
		return fmt.Errorf("database ping failed: %w", err)
	}

	return nil
}

// Close is a no-op: the DB connection is shared (deps/closer) and is NOT closed here.
func (p *Plugin) Close() error {
	return nil
}
