package cli

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/assanoff/skit/app"
	"github.com/assanoff/skit/logger"

	"github.com/assanoff/stend/internal/core"
	"github.com/assanoff/stend/internal/deps"
	"github.com/assanoff/stend/internal/plugins/consumer"
	dockermod "github.com/assanoff/stend/internal/plugins/docker"
	"github.com/assanoff/stend/internal/plugins/grpcbridge"
	hurlmod "github.com/assanoff/stend/internal/plugins/hurl"
	"github.com/assanoff/stend/internal/plugins/mockserver"
	"github.com/assanoff/stend/internal/plugins/publisher"
	"github.com/assanoff/stend/internal/plugins/querier"
	scenariomod "github.com/assanoff/stend/internal/plugins/scenario"
	"github.com/assanoff/stend/internal/plugins/websocket"
)

// serveCommand is `stend serve`: the server of the sidecar. go-flags fills
// its core.Options from the flags and the environment.
type serveCommand struct {
	core.Options
}

// Execute starts the HTTP server with its modules and serves until SIGINT or
// SIGTERM, which skit app handles.
func (c *serveCommand) Execute(_ []string) error {
	config, err := core.LoadConfig(c.Options)
	if err != nil {
		return err
	}

	// The default logger too: the modules log with the package-level slog.
	skitLogger := newSkitLogger(config.LogLevel)
	slog.SetDefault(skitLogger)

	slog.Info("Starting stend...")

	ctx := context.Background()

	// The database and the broker: the modules open them, and the closer of
	// skit app closes them after the server.
	d := &deps.Deps{Opts: config, Logger: skitLogger}
	if err := app.InitDeps(d, deps.Initializers); err != nil {
		return err
	}

	server := core.NewServer(config, skitLogger)
	registerPlugins(ctx, server, config, d)

	if err := server.Run(ctx); err != nil {
		return err
	}
	slog.Info("Server stopped")
	return nil
}

// newSkitLogger returns the JSON logger of a server, on stdout; a level that is
// not known is info.
func newSkitLogger(level string) *slog.Logger {
	lvl := logger.LevelInfo
	switch strings.ToLower(level) {
	case "debug":
		lvl = logger.LevelDebug
	case "warn", "warning":
		lvl = logger.LevelWarn
	case "error":
		lvl = logger.LevelError
	}
	return logger.New(os.Stdout, logger.Config{Service: "stend", Level: lvl})
}

// registerPlugins registers the modules that config enables. One that does not
// start is logged, and the server goes on without it.
func registerPlugins(ctx context.Context, server *core.Server,
	config *core.Config, d *deps.Deps) {
	register := func(name string, plugin core.Plugin, options map[string]any) {
		if err := server.RegisterPlugin(plugin, true, options); err != nil {
			slog.Error("Failed to register "+name+" plugin", "error", err)
		}
	}

	// The runner resets the database through the querier of this stend.
	selfBase := fmt.Sprintf("http://localhost:%d", config.Port)
	register("Hurl", hurlmod.New(config.Workspace, selfBase), nil)
	register("Scenario", scenariomod.New(config.Workspace), nil)

	mocks := config.Plugins.MockServer
	register("MockServer", mockserver.New(), map[string]any{
		"mock_port":             mocks.MockPort,
		"history_retention":     mocks.HistoryRetention,
		"persistence_directory": mocks.PersistenceDir,
		"initial_mocks_file":    mocks.InitialMocksFile,
	})
	if config.Plugins.Querier.Enabled {
		register("Querier", querier.New(d.DB(ctx)), nil)
	}
	if config.Plugins.Publisher.Enabled {
		register("Publisher", publisher.New(d.BrokerConn(ctx)), nil)
	}
	if cfg := config.Plugins.Consumer; cfg.Enabled {
		register("Consumer", consumer.New(d.BrokerConn(ctx)),
			map[string]any{"config_file": cfg.ConfigFile})
	}
	if cfg := config.Plugins.Docker; cfg.Enabled {
		register("Docker", dockermod.New(cfg.Socket, cfg.Project), nil)
	}
	if cfg := config.Plugins.GRPC; cfg.Enabled {
		register("gRPC", grpcbridge.New(cfg.Target, cfg.Descriptors), nil)
	}
	if cfg := config.Plugins.WebSocket; cfg.Enabled {
		register("WebSocket", websocket.New(), map[string]any{
			"ws_url":              cfg.WSURL,
			"token_secret":        cfg.TokenSecret,
			"subscription_secret": cfg.SubscriptionSecret,
		})
	}
}
