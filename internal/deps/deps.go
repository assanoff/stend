// Package deps wires stend's shared infrastructure via the skit assembly
// pattern: a Deps container of lazy dim.Provider fields plus an ordered
// Initializers slice run by app.InitDeps. Each initializer assigns a provider
// and returns its cleanup, which app.InitDeps registers with the global closer
// (released LIFO on shutdown by app.Run's closer.CloseSync).
//
// Providers are lazy (dim): a resource is dialed only when its provider is first
// called, so an initializer that no enabled module touches costs nothing.
package deps

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/assanoff/skit/app"
	"github.com/assanoff/skit/broker/rabbitmq"
	"github.com/assanoff/skit/dbx"
	"github.com/assanoff/skit/dbx/pg"
	"github.com/assanoff/skit/dim"
	"github.com/jmoiron/sqlx"

	"github.com/assanoff/stend/internal/core"
)

// Deps holds stend's shared infrastructure as lazy providers. Modules receive
// resolved resources (e.g. the RabbitMQ Conn) rather than constructing their
// own, so connection lifecycle is owned centrally by the closer.
type Deps struct {
	Opts   *core.Config
	Logger *slog.Logger

	// BrokerConn is the shared, auto-reconnecting RabbitMQ connection used by the
	// publisher and consumer. Built lazily on first use.
	BrokerConn dim.Provider[*rabbitmq.Conn]

	// DB is the shared Postgres pool (sqlx over pgx) used by the querier. Built
	// lazily on first use — postgres is never dialed when the querier is disabled.
	DB dim.Provider[*sqlx.DB]
}

// Initializers runs in order: infrastructure first. Plain data — a caller that
// needs only a subset can pass its own slice to app.InitDeps.
var Initializers = []app.Initializer[Deps]{
	initBroker,
	initStore,
}

// initBroker wires the shared RabbitMQ connection provider (skit
// broker/rabbitmq). The settings come from the publisher config block;
// publisher and consumer share one broker.
func initBroker(d *Deps) (dim.CleanupFunc, error) {
	var cleanup dim.CleanupFunc
	d.BrokerConn, cleanup = dim.NewResource("BrokerConn", func(_ context.Context) (*rabbitmq.Conn, dim.CleanupFunc, error) {
		pub := d.Opts.Plugins.Publisher
		conn, err := rabbitmq.Dial(rabbitmq.Config{
			User:     pub.User,
			Password: pub.Password,
			Host:     pub.Host,
			Port:     pub.Port,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("deps: dial rabbitmq: %w", err)
		}
		return conn, conn.Close, nil
	})
	return cleanup, nil
}

// initStore wires the shared Postgres pool (skit dbx/pg: pgx, timezone=utc) from
// the querier config block. Local stend → no TLS (DisableTLS), matching
// QuerierConfig.DSN (`sslmode=disable`). The querier runs raw SQL through sqlx,
// so the provider gives it the sqlx pool inside the dbx one.
func initStore(d *Deps) (dim.CleanupFunc, error) {
	q := d.Opts.Plugins.Querier
	var cleanup dim.CleanupFunc
	d.DB, cleanup = dim.NewResource("DB", func(ctx context.Context) (*sqlx.DB, dim.CleanupFunc, error) {
		db, err := pg.Open(pg.Config{
			User:         q.User,
			Password:     q.Pass,
			Host:         q.Host + ":" + q.Port,
			Name:         q.Name,
			DisableTLS:   true,
			MaxOpenConns: 10,
			MaxIdleConns: 5,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("deps: open postgres: %w", err)
		}
		if err := dbx.StatusCheck(ctx, db); err != nil {
			_ = db.Close()
			return nil, nil, fmt.Errorf("deps: postgres status check: %w", err)
		}
		return db.DB, func() error { return db.Close() }, nil
	})
	return cleanup, nil
}
