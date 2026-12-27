// Package querier is the module of the sidecar that runs SQL on the Postgres of
// the stand, for the tests and for its own UI page.
package querier

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/assanoff/skit/dbx"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/assanoff/stend/internal/core"
)

// How long a statement may take: one that reads, and one that writes, as a batch
// INSERT may carry many rows.
const (
	queryTimeout = 5 * time.Second
	execTimeout  = 15 * time.Second
)

// Plugin serves the unified querier contract (QUERY/POST /api/querier, see
// unified.go) and its UI on the shared Postgres pool.
type Plugin struct {
	db *dbx.DB
}

// New creates a Querier plugin on top of the shared Postgres pool
// (skit dbx/sqlx over pgx) obtained from deps.
func New(db *dbx.DB) *Plugin {
	return &Plugin{db: db}
}

// Name returns the plugin name, the one of its routes.
func (p *Plugin) Name() string { return "querier" }

// DisplayName returns the name shown to people.
func (p *Plugin) DisplayName() string { return "SQL Querier" }

// Description returns the plugin description.
func (p *Plugin) Description() string {
	return "Execute SQL queries and manage PostgreSQL database"
}

// Icon returns the plugin icon.
func (p *Plugin) Icon() string { return "🗄️" }

// Initialize checks that there is a DB connection; it comes from the shared
// deps.
func (p *Plugin) Initialize(core.PluginConfig) error {
	if p.db == nil {
		return errors.New("no database connection")
	}
	slog.Info("Querier plugin initialized successfully")
	return nil
}

// Install registers routes with full paths via the transport seam (without importing the router).
func (p *Plugin) Install(handle func(pattern string, h http.Handler)) {
	// Unified contract: a single path, with the method chosen by semantics.
	// QUERY ("GET with a body") reads; POST mutates. Dispatch is by operation.
	handle("QUERY /api/querier", http.HandlerFunc(p.readHandler))
	handle("POST /api/querier", http.HandlerFunc(p.writeHandler))

	// UI module: the page plus htmx fragments. GET /api/querier does not clash
	// with QUERY/POST (different methods). run/preview build SQL with the same
	// builders and render HTML instead of JSON.
	handle("GET /api/querier", http.HandlerFunc(p.pageHandler))
	handle("POST /api/querier/ui/run", uiHandle(p.runFragment))
	handle("POST /api/querier/ui/preview", uiHandle(p.previewFragment))
}

// HasUI reports whether the plugin has a UI.
func (p *Plugin) HasUI() bool { return true }

// UIPath returns the path of the querier UI page (GET /api/querier).
func (p *Plugin) UIPath() string { return "/api/querier" }

// HealthCheck asks the database for an answer.
func (p *Plugin) HealthCheck() error {
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()
	if err := p.db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping the database: %w", err)
	}
	return nil
}

// Close is a no-op: the DB connection is shared (deps/closer) and is NOT closed here.
func (p *Plugin) Close() error { return nil }
