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

// ServeCommand runs the long-lived server. It embeds core.Options so that
// go-flags fills the configuration directly from flags and env (the skit
// idiom).
type ServeCommand struct {
	core.Options
}

// Execute implements flags.Commander — the entry point of the `serve` subcommand.
func (c *ServeCommand) Execute(_ []string) error {
	return runServe(c.Options)
}

// runServe starts the HTTP server and modules: config → logger → deps (skit
// app) → server → app.Run (signals + graceful shutdown). opts arrive already
// parsed by go-flags.
func runServe(opts core.Options) error {
	config, err := core.LoadConfig(opts)
	if err != nil {
		return err
	}

	// Unified logging on the skit logger (slog). Set it as the default: the
	// package-level slog.* calls in every module go to it; the config sets the level.
	skitLogger := newSkitLogger(config.LogLevel)
	slog.SetDefault(skitLogger)

	slog.Info("Starting stend...")

	ctx := context.Background()

	// Infrastructure dependencies via skit app: dim providers + cleanup
	// registration in the global closer (LIFO on shutdown in app.Run).
	d := &deps.Deps{Opts: config, Logger: skitLogger}
	if err := app.InitDeps(d, deps.Initializers); err != nil {
		return err
	}

	server := core.NewServer(config, skitLogger)
	registerPlugins(ctx, server, config, d)

	// skit app.Run owns signals and graceful shutdown; it blocks until a signal.
	if err := server.Run(ctx); err != nil {
		return err
	}
	slog.Info("Server stopped")
	return nil
}

// newSkitLogger builds the skit logger (lifecycle + modules via package-level slog).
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

func registerPlugins(ctx context.Context, server *core.Server, config *core.Config, d *deps.Deps) {
	// Hurl Runner (UI) — always enabled; works when tests/ is mounted and hurl is in the image.
	// selfBase is stend's own address: the UI calls its own /api/querier to reset
	// the DB between matrix variants.
	selfBase := fmt.Sprintf("http://localhost:%d", config.Port)
	if err := server.RegisterPlugin(hurlmod.New(config.Workspace, selfBase), true, nil); err != nil {
		slog.Error("Failed to register Hurl plugin", "error", err)
	}

	// Scenario Constructor (UI) — always enabled; writes to scenarios/ and compiles to .hurl.
	if err := server.RegisterPlugin(scenariomod.New(config.Workspace), true, nil); err != nil {
		slog.Error("Failed to register Scenario plugin", "error", err)
	}

	// MockServer Plugin (always enabled)
	if config.Plugins.MockServer.Enabled {
		plugin := mockserver.New()
		pluginConfig := map[string]any{
			"mock_port":             config.Plugins.MockServer.MockPort,
			"history_retention":     config.Plugins.MockServer.HistoryRetention,
			"persistence_directory": config.Plugins.MockServer.PersistenceDir,
			"initial_mocks_file":    config.Plugins.MockServer.InitialMocksFile,
		}
		if err := server.RegisterPlugin(plugin, true, pluginConfig); err != nil {
			slog.Error("Failed to register MockServer plugin", "error", err)
		}
	}

	// Querier Plugin — Postgres pool from the shared deps (skit dbx/sqlx over pgx).
	if config.Plugins.Querier.Enabled {
		plugin := querier.New(d.DB(ctx))
		if err := server.RegisterPlugin(plugin, true, nil); err != nil {
			slog.Error("Failed to register Querier plugin", "error", err)
		}
	}

	// Publisher Plugin — the RabbitMQ connection comes from the shared deps (skit
	// broker/rabbitmq over go-rabbitmq) instead of being created inside the plugin.
	if config.Plugins.Publisher.Enabled {
		plugin := publisher.New(d.BrokerConn(ctx))
		if err := server.RegisterPlugin(plugin, true, nil); err != nil {
			slog.Error("Failed to register Publisher plugin", "error", err)
		}
	}

	// Consumer Plugin — connection from the shared deps (skit broker/rabbitmq → go-rabbitmq).
	if config.Plugins.Consumer.Enabled {
		plugin := consumer.New(d.BrokerConn(ctx))
		pluginConfig := map[string]any{
			"config_file": config.Plugins.Consumer.ConfigFile,
		}
		if err := server.RegisterPlugin(plugin, true, pluginConfig); err != nil {
			slog.Error("Failed to register Consumer plugin", "error", err)
		}
	}

	// Docker Plugin — commands in the containers of stend's own compose project
	// (e.g. a service's CronJob task); requires the mounted Docker socket.
	if config.Plugins.Docker.Enabled {
		plugin := dockermod.New(config.Plugins.Docker.Socket, config.Plugins.Docker.Project)
		if err := server.RegisterPlugin(plugin, true, nil); err != nil {
			slog.Error("Failed to register Docker plugin", "error", err)
		}
	}

	// gRPC bridge — calls of the service's gRPC API made with JSON.
	if cfg := config.Plugins.GRPC; cfg.Enabled {
		plugin := grpcbridge.New(cfg.Target, cfg.Descriptors)
		if err := server.RegisterPlugin(plugin, true, nil); err != nil {
			slog.Error("Failed to register gRPC plugin", "error", err)
		}
	}

	// WebSocket Plugin
	if config.Plugins.WebSocket.Enabled {
		plugin := websocket.New()
		pluginConfig := map[string]any{
			"ws_url":              config.Plugins.WebSocket.WSURL,
			"token_secret":        config.Plugins.WebSocket.TokenSecret,
			"subscription_secret": config.Plugins.WebSocket.SubscriptionSecret,
		}
		if err := server.RegisterPlugin(plugin, true, pluginConfig); err != nil {
			slog.Error("Failed to register WebSocket plugin", "error", err)
		}
	}
}
