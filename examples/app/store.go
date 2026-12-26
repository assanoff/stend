package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrations embed.FS

var errNotFound = errors.New("order not found")

// order is an order as the API takes and returns it. Clients set SKU and
// Quantity; the rest is overwritten.
type order struct {
	ID        int64     `json:"id"`
	SKU       string    `json:"sku"`
	Quantity  int       `json:"quantity"`
	Total     int64     `json:"total"` // in cents
	CreatedAt time.Time `json:"created_at"`
}

// store keeps the orders in PostgreSQL.
type store struct{ pool *pgxpool.Pool }

// openStore connects to the database at url, waits until it answers and
// applies the migrations.
func openStore(ctx context.Context, url string) (*store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("read DATABASE_URL: %w", err)
	}
	s := &store{pool: pool}
	if err := s.prepare(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

func (s *store) prepare(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	for {
		err := s.ping(ctx)
		if err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for the database: %w", err)
		case <-time.After(200 * time.Millisecond):
		}
	}
	files, err := fs.Glob(migrations, "migrations/*.sql") // in name order
	if err != nil {
		return fmt.Errorf("list the migrations: %w", err)
	}
	for _, f := range files {
		sql, err := migrations.ReadFile(f)
		if err != nil {
			return fmt.Errorf("read %s: %w", f, err)
		}
		if _, err := s.pool.Exec(ctx, string(sql)); err != nil {
			return fmt.Errorf("apply %s: %w", f, err)
		}
	}
	return nil
}

func (s *store) close() { s.pool.Close() }

func (s *store) ping(ctx context.Context) error { return s.pool.Ping(ctx) }

func (s *store) insert(ctx context.Context, o order) (order, error) {
	err := s.pool.QueryRow(ctx, `
		INSERT INTO orders (sku, quantity, total) VALUES ($1, $2, $3)
		RETURNING id, created_at`, o.SKU, o.Quantity, o.Total).
		Scan(&o.ID, &o.CreatedAt)
	if err != nil {
		return order{}, fmt.Errorf("insert an order: %w", err)
	}
	return o, nil
}

func (s *store) find(ctx context.Context, id int64) (order, error) {
	orders, err := s.query(ctx, `WHERE id = $1`, id)
	switch {
	case err != nil:
		return order{}, fmt.Errorf("find order %d: %w", id, err)
	case len(orders) == 0:
		return order{}, fmt.Errorf("find order %d: %w", id, errNotFound)
	}
	return orders[0], nil
}

// latest returns the newest 100 orders, newest first.
func (s *store) latest(ctx context.Context) ([]order, error) {
	orders, err := s.query(ctx, `ORDER BY id DESC LIMIT 100`)
	if err != nil {
		return nil, fmt.Errorf("list the orders: %w", err)
	}
	return orders, nil
}

// query returns the orders that tail, the end of a SELECT, picks.
func (s *store) query(ctx context.Context, tail string,
	args ...any) ([]order, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, sku, quantity, total, created_at FROM orders `+tail, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[order])
}
