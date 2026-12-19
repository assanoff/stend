package cli

import (
	"context"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/assanoff/stend/internal/manifest"
	"github.com/assanoff/stend/internal/server"
)

// serverCommand is `stend server`: the server of this machine, which shows
// the history of its runs in a browser. It is not `stend serve`, the
// sidecar of a stand.
type serverCommand struct {
	Addr          string        `long:"addr" env:"STEND_SERVER_ADDR" value-name:"HOST:PORT" default:"127.0.0.1:7070" description:"the address to listen on: a loopback one, since the server has no authentication"`
	Agent         bool          `long:"agent" description:"also execute the queue: run the queued runs on the stands of their projects, bringing a stand up when it is not"`
	Workers       int           `long:"workers" value-name:"N" default:"2" description:"with --agent: how many runs go at once, each on a stand of its own"`
	HoldOnFailure time.Duration `long:"hold-on-failure" value-name:"DURATION" default:"30m" description:"with --agent: how long a failed run holds its stand, so that the agent runs nothing there; 0 holds none"`
	Retention     time.Duration `long:"retention" value-name:"DURATION" default:"720h" description:"how long the report, coverage report and log of a run are kept after it ends; 0 keeps them"`
}

func (c *serverCommand) Execute(args []string) error {
	if err := noMore("server", args); err != nil {
		return err
	}
	home, err := manifest.Home()
	if err != nil {
		return err
	}
	// The server lives long: a relative STEND_HOME means where it started.
	if home, err = filepath.Abs(home); err != nil {
		return err
	}
	// The JSON log on stdout, as the sidecar's: skit's closer logs to
	// the default logger.
	log := newSkitLogger("info")
	slog.SetDefault(log)
	ctx := context.Background()
	s, err := server.New(ctx, server.Config{
		Addr:          c.Addr,
		Home:          home,
		Retention:     c.Retention,
		Agent:         c.Agent,
		Workers:       c.Workers,
		HoldOnFailure: c.HoldOnFailure,
		Environ:       startEnviron,
		Logger:        log,
	})
	if err != nil {
		return err
	}
	return s.Run(ctx)
}
