// App is the service that the examples of stend test: it takes orders, asks an
// external API for the price of each one, and keeps them in PostgreSQL.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const (
	startTimeout   = 30 * time.Second // for the database to answer at start
	stopTimeout    = 10 * time.Second // for the requests in flight at the end
	requestTimeout = 3 * time.Second  // for one request
	priceTimeout   = time.Second      // for an answer of the prices API
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, log); err != nil {
		log.Error("stopped", "err", err)
		os.Exit(1)
	}
}

// run serves the API until ctx ends.
func run(ctx context.Context, log *slog.Logger) error {
	db, err := openStore(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.close()

	a := &api{log: log, db: db, prices: &prices{
		url:    os.Getenv("PRICES_URL"),
		client: &http.Client{Timeout: priceTimeout},
	}}
	srv := &http.Server{
		Addr:              ":8080",
		Handler:           a.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	log.Info("listening", "addr", srv.Addr)

	select {
	case err := <-failed:
		return fmt.Errorf("listen on %s: %w", srv.Addr, err)
	case <-ctx.Done():
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		return fmt.Errorf("shut down: %w", err)
	}
	return nil
}
