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
	"time"

	"github.com/assanoff/skit/app"
	"github.com/assanoff/skit/broker/rabbitmq"
	"github.com/assanoff/skit/dbx"
	"github.com/assanoff/skit/dbx/pg"
	"github.com/assanoff/skit/dim"
	"github.com/assanoff/skit/retry"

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

	// DB is the shared Postgres pool (dbx over sqlx over pgx) used by the
	// querier. Built lazily on first use — postgres is never dialed when the
	// querier is disabled.
	DB dim.Provider[*dbx.DB]
}

// Initializers runs in order: infrastructure first. Plain data — a caller that
// needs only a subset can pass its own slice to app.InitDeps.
var Initializers = []app.Initializer[Deps]{
	initBroker,
	initStore,
}

// brokerDialBackoff paces the dials of a RabbitMQ that is still starting: in
// compose it may pass its healthcheck before the AMQP listener accepts
// connections. The attempts span about 30 s, as long as the Postgres status
// check waits (dbx.DefaultStatusCheckTimeout).
var brokerDialBackoff = retry.Backoff{
	Base:        250 * time.Millisecond,
	Max:         2 * time.Second,
	Factor:      2,
	MaxAttempts: 18,
}

// initBroker wires the shared RabbitMQ connection provider (skit
// broker/rabbitmq). The settings come from the publisher config block;
// publisher and consumer share one broker.
func initBroker(d *Deps) (dim.CleanupFunc, error) {
	var cleanup dim.CleanupFunc
	d.BrokerConn, cleanup = dim.NewResource("BrokerConn", func(ctx context.Context) (*rabbitmq.Conn, dim.CleanupFunc, error) {
		pub := d.Opts.Plugins.Publisher
		cfg := rabbitmq.Config{
			User:     pub.User,
			Password: pub.Password,
			Host:     pub.Host,
			Port:     pub.Port,
		}
		var conn *rabbitmq.Conn
		err := retry.Do(ctx, retry.Config{
			Backoff: brokerDialBackoff,
			OnRetry: func(attempt int, err error) {
				d.Logger.WarnContext(ctx, "deps: rabbitmq is not ready, retrying",
					"attempt", attempt, "error", err)
			},
		}, func(context.Context) error {
			var err error
			conn, err = rabbitmq.Dial(cfg)
			return err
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
// QuerierConfig.DSN (`sslmode=disable`). The querier runs raw SQL through the
// sqlx pool that dbx.DB embeds and truncates through dbx.WithinTran.
func initStore(d *Deps) (dim.CleanupFunc, error) {
	q := d.Opts.Plugins.Querier
	var cleanup dim.CleanupFunc
	d.DB, cleanup = dim.NewResource("DB", func(ctx context.Context) (*dbx.DB, dim.CleanupFunc, error) {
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
		return db, db.Close, nil
	})
	return cleanup, nil
}
