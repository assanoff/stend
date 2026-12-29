package cli

import (
	"context"
	"log/slog"
	"net"
	"os"
	"strconv"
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
func (c *serveCommand) Execute(args []string) error {
	if err := noMore("serve", args); err != nil {
		return err
	}
	config := core.LoadConfig(c.Options)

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
	if err := registerPlugins(ctx, server, config, d); err != nil {
		return err
	}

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

// selfURL returns the URL at which the server of config reaches its own API:
// the address it listens on, or localhost when that is every address.
func selfURL(config *core.Config) string {
	host := config.Host
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(config.Port))
}

// registerPlugins registers the modules that config enables. One that does not
// start is logged, and the server goes on without it. Without the mocks it does
// not: the calls of the service would reach whoever holds their port.
func registerPlugins(ctx context.Context, server *core.Server, config *core.Config, d *deps.Deps) error {
	register := func(name string, plugin core.Plugin, options map[string]any) {
		if err := server.RegisterPlugin(plugin, options); err != nil {
			slog.Error("Failed to register "+name+" plugin", "error", err)
		}
	}

	// The runner resets the database through the querier of this stend.
	register("Hurl", hurlmod.New(config.Workspace, selfURL(config)), nil)
	register("Scenario", scenariomod.New(config.Workspace), nil)

	mocks := config.Plugins.MockServer
	err := server.RegisterPlugin(mockserver.New(), map[string]any{
		"mock_host":             mocks.Host,
		"mock_port":             mocks.MockPort,
		"history_retention":     mocks.HistoryRetention,
		"persistence_directory": mocks.PersistenceDir,
		"initial_mocks_file":    mocks.InitialMocksFile,
	})
	if err != nil {
		return err
	}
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
	return nil
}
