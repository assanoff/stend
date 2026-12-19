package server

import (
	"context"
	"log/slog"
	"time"

	"github.com/assanoff/skit/worker"

	"github.com/assanoff/stend/internal/history"
)

// retentionEvery is how often the files of old runs are removed, after
// the first time at the start of the server.
const retentionEvery = 24 * time.Hour

// retention removes the files of the runs that ended longer than keep ago:
// their report, coverage report and log. Their rows and results stay, so
// the history of a test does not break off.
type retention struct {
	store *history.Store
	keep  time.Duration
	now   func() time.Time
	log   *slog.Logger
}

// loop returns the loop that removes the files at once and then every
// retentionEvery.
func (r retention) loop() *worker.Loop {
	return worker.NewLoop(r.log, worker.LoopConfig{
		Name:               "retention",
		Interval:           retentionEvery,
		ImmediateFirstTick: true,
	}, r.sweep)
}

// sweep removes the files of the runs that ended before now minus keep.
func (r retention) sweep(ctx context.Context) error {
	n, err := r.store.RemoveFiles(ctx, r.now().Add(-r.keep))
	if n > 0 {
		r.log.InfoContext(ctx, "Files of old runs removed", "runs", n,
			"retention", r.keep.String())
	}
	return err
}
