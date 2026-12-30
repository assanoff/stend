// Package core is the server of the sidecar (stend serve): its configuration,
// the registry of its modules (Plugin) and the HTTP server that serves their
// routes.
package core

import (
	"cmp"
	"log/slog"
	"os"

	skitconfig "github.com/assanoff/skit/config"
)

// DefaultHost is the address stend serve listens on when it is given none: the
// server has no authentication, so only this machine reaches it. The image of
// stend sets STEND_HOST to every address of its container.
const DefaultHost = "127.0.0.1"

// Options are stend's global settings: flags+env+dotenv through a single
// go-flags tag (the skit idiom; internal/cli parses them with skit `config`).
// Embedded into the CLI Opts as the serve surface. Plugin infrastructure
// configuration is loaded separately from the environment and optional `*.env`
// files (postgres.env/rabbitmq.env/centrifugo.env/grpc.env) — see
// loadPluginsConfig.
type Options struct {
	Host         string   `long:"host"          env:"STEND_HOST"          default:"127.0.0.1" description:"address to listen on, for the API and the mocks; 0.0.0.0: every address, as the image of stend sets"`
	Port         int      `long:"port"          env:"STEND_PORT"          default:"8081" description:"HTTP server port (admin + API)"`
	AllowHosts   []string `long:"allow-host" env:"STEND_ALLOW_HOST" env-delim:"," value-name:"NAME" description:"answer to this host name too (repeatable; in the variable separated by commas), as that of an ingress; by default only to addresses, names without a dot and those of a private network"`
	LogLevel     string   `long:"log-level"     env:"STEND_LOG_LEVEL"     default:"info" description:"log level: debug|info|warn|error"`
	MocksDir     string   `long:"mocks-dir"     env:"STEND_MOCKS_DIR"     description:"mock persistence directory (default: sessions)"`
	InitialMocks string   `long:"initial-mocks" env:"STEND_INITIAL_MOCKS" description:"initial mocks file"`
	Workspace    string   `long:"workspace"     env:"STEND_WORKSPACE"     description:"workspace root: dir with per-service test bundles (default: cwd). Single dir with tests/ = one service."`
}

// Config holds the global application configuration.
type Config struct {
	// Host is the address the HTTP server listens on.
	Host string

	// Port is the HTTP server port (admin UI and API).
	Port int

	// AllowHosts are the host names the server answers to beside those that
	// no public site can have (origin.PrivateHost).
	AllowHosts []string

	// LogLevel is the log level.
	LogLevel string

	// Workspace is the workspace root: a directory with per-service test bundles
	// (empty → cwd).
	Workspace string

	// Plugins is the plugin configuration.
	Plugins PluginsConfig
}

// PluginsConfig holds the configuration of all plugins.
type PluginsConfig struct {
	MockServer MockServerConfig
	Querier    QuerierConfig
	Publisher  PublisherConfig
	Consumer   ConsumerConfig
	WebSocket  WebSocketConfig
	Docker     DockerConfig
	GRPC       GRPCConfig
}

// MockServerConfig is the MockServer plugin configuration.
type MockServerConfig struct {
	Host             string
	MockPort         int
	HistoryRetention int
	PersistenceDir   string
	InitialMocksFile string
}

// QuerierConfig is the Querier plugin configuration.
type QuerierConfig struct {
	Enabled bool
	Host    string
	Port    string
	User    string
	Pass    string
	Name    string
}

// PublisherConfig is the Publisher plugin configuration.
type PublisherConfig struct {
	Enabled  bool
	Host     string
	Port     string
	User     string
	Password string
}

// ConsumerConfig is the Consumer plugin configuration.
type ConsumerConfig struct {
	Enabled    bool
	Host       string
	Port       string
	User       string
	Password   string
	ConfigFile string
}

// WebSocketConfig is the WebSocket plugin configuration.
type WebSocketConfig struct {
	Enabled            bool
	WSURL              string
	TokenSecret        string
	SubscriptionSecret string
}

// DockerConfig is the Docker plugin configuration: commands in the containers
// of stend's own compose project. Enabled when STEND_DOCKER_PROJECT is set and
// the Docker socket is mounted (STEND_DOCKER_SOCKET, /var/run/docker.sock by
// default).
type DockerConfig struct {
	Enabled bool
	Socket  string
	Project string
}

// GRPCConfig is the gRPC bridge configuration.
type GRPCConfig struct {
	Enabled bool
	// Target is the gRPC server of the service under test, a host:port.
	Target string
	// Descriptors is the path of a descriptor set; empty, the bridge asks the
	// server by reflection.
	Descriptors string
}

// LoadConfig builds the configuration from the global settings (opts come from
// the CLI layer: go-flags + env + `.env`) and the optional plugin `*.env` files.
// Flags and arguments are parsed by the CLI layer (internal/cli); this function
// receives already resolved values.
func LoadConfig(opts Options) *Config {
	// An empty host would listen on every address: one given so, as with
	// STEND_HOST= in the environment, is the default.
	opts.Host = cmp.Or(opts.Host, DefaultHost)
	return &Config{
		Host:       opts.Host,
		Port:       opts.Port,
		AllowHosts: opts.AllowHosts,
		LogLevel:   opts.LogLevel,
		Workspace:  opts.Workspace,
		Plugins:    loadPluginsConfig(opts),
	}
}

func loadPluginsConfig(opts Options) PluginsConfig {
	plugins := PluginsConfig{
		// The mock server is always on.
		MockServer: MockServerConfig{
			Host:             opts.Host,
			MockPort:         8080,
			HistoryRetention: 0,
			PersistenceDir:   cmp.Or(opts.MocksDir, "sessions"),
			InitialMocksFile: opts.InitialMocks,
		},
		Querier: loadQuerierConfig(),
	}

	// Publisher and Consumer - loaded from rabbitmq.env or the environment
	if rabbitCfg := loadRabbitMQConfig(); rabbitCfg != nil {
		plugins.Publisher = PublisherConfig{
			Enabled:  true,
			Host:     rabbitCfg.Host,
			Port:     rabbitCfg.Port,
			User:     rabbitCfg.User,
			Password: rabbitCfg.Password,
		}
		plugins.Consumer = ConsumerConfig{
			Enabled:    true,
			Host:       rabbitCfg.Host,
			Port:       rabbitCfg.Port,
			User:       rabbitCfg.User,
			Password:   rabbitCfg.Password,
			ConfigFile: "consumer-config.yml",
		}
	}

	plugins.WebSocket = loadCentrifugoConfig()
	plugins.Docker = loadDockerConfig()
	plugins.GRPC = loadGRPCConfig()

	return plugins
}

// loadGRPCConfig enables the gRPC bridge when GRPC_TARGET is set, in grpc.env
// or in the environment.
func loadGRPCConfig() GRPCConfig {
	const envFile = "grpc.env"
	if err := skitconfig.LoadDotenv(envFile); err != nil {
		slog.Warn("Failed to load gRPC config", "file", envFile, "error", err)
		return GRPCConfig{}
	}
	target := os.Getenv("GRPC_TARGET")
	if target == "" {
		if _, err := os.Stat(envFile); err == nil {
			slog.Warn("gRPC config incomplete, plugin disabled", "file", envFile)
		}
		return GRPCConfig{}
	}
	slog.Info("gRPC plugin configuration loaded", "target", target)
	return GRPCConfig{
		Enabled:     true,
		Target:      target,
		Descriptors: os.Getenv("GRPC_DESCRIPTORS"),
	}
}

// loadDockerConfig enables the Docker plugin only if the test environment gave
// stend the name of its compose project and the Docker socket.
func loadDockerConfig() DockerConfig {
	project := os.Getenv("STEND_DOCKER_PROJECT")
	if project == "" {
		slog.Debug("STEND_DOCKER_PROJECT not set, docker plugin disabled")
		return DockerConfig{}
	}
	socket := cmp.Or(os.Getenv("STEND_DOCKER_SOCKET"), "/var/run/docker.sock")
	if _, err := os.Stat(socket); err != nil {
		slog.Warn("Docker socket not mounted, docker plugin disabled", "socket", socket, "error", err)
		return DockerConfig{}
	}
	slog.Info("Docker plugin configuration loaded", "project", project)
	return DockerConfig{
		Enabled: true,
		Socket:  socket,
		Project: project,
	}
}

// allSet reports whether the variables keys of a module are all set. If not, it
// logs msg with the missing ones when the module looks meant to be on: its
// envFile is there, or one of them is set.
func allSet(msg, envFile string, keys ...string) bool {
	var missing []string
	for _, k := range keys {
		if os.Getenv(k) == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) == 0 {
		return true
	}
	if _, err := os.Stat(envFile); err == nil || len(missing) < len(keys) {
		slog.Warn(msg, "file", envFile, "missing", missing)
	}
	return false
}

// loadQuerierConfig enables the querier when all its variables are set, in
// postgres.env or in the environment.
func loadQuerierConfig() QuerierConfig {
	const envFile = "postgres.env"
	if err := skitconfig.LoadDotenv(envFile); err != nil {
		slog.Warn("Failed to load querier config", "file", envFile, "error", err)
		return QuerierConfig{}
	}

	if !allSet("Querier config incomplete, plugin disabled", envFile,
		"DB_HOST", "DB_PORT", "DB_USER", "DB_PASS", "DB_NAME") {
		return QuerierConfig{}
	}

	cfg := QuerierConfig{
		Enabled: true,
		Host:    os.Getenv("DB_HOST"),
		Port:    os.Getenv("DB_PORT"),
		User:    os.Getenv("DB_USER"),
		Pass:    os.Getenv("DB_PASS"),
		Name:    os.Getenv("DB_NAME"),
	}

	slog.Info("Querier plugin configuration loaded", "host", cfg.Host)
	return cfg
}

type rabbitMQConfig struct {
	Host     string
	Port     string
	User     string
	Password string
}

// loadRabbitMQConfig enables the publisher and the consumer when all their
// variables are set, in rabbitmq.env or in the environment.
func loadRabbitMQConfig() *rabbitMQConfig {
	const envFile = "rabbitmq.env"
	if err := skitconfig.LoadDotenv(envFile); err != nil {
		slog.Warn("Failed to load RabbitMQ config", "file", envFile, "error", err)
		return nil
	}

	if !allSet("RabbitMQ config incomplete, plugins disabled", envFile,
		"EVENTSOURCE_HOST", "EVENTSOURCE_PORT", "EVENTSOURCE_USER",
		"EVENTSOURCE_PASSWORD") {
		return nil
	}

	cfg := &rabbitMQConfig{
		Host:     os.Getenv("EVENTSOURCE_HOST"),
		Port:     os.Getenv("EVENTSOURCE_PORT"),
		User:     os.Getenv("EVENTSOURCE_USER"),
		Password: os.Getenv("EVENTSOURCE_PASSWORD"),
	}

	slog.Info("RabbitMQ plugins configuration loaded", "host", cfg.Host)
	return cfg
}

// loadCentrifugoConfig enables the WebSocket plugin when centrifugo.env is there
// and all its variables are set.
func loadCentrifugoConfig() WebSocketConfig {
	const envFile = "centrifugo.env"
	if _, err := os.Stat(envFile); os.IsNotExist(err) {
		slog.Debug("Centrifugo config file not found, plugin disabled", "file", envFile)
		return WebSocketConfig{}
	}

	if err := skitconfig.LoadDotenv(envFile); err != nil {
		slog.Warn("Failed to load Centrifugo config", "file", envFile, "error", err)
		return WebSocketConfig{}
	}

	if !allSet("Centrifugo config incomplete, plugin disabled", envFile,
		"CENTRIFUGO_WS_URL", "CENTRIFUGO_TOKEN_SECRET",
		"CENTRIFUGO_SUBSCRIPTION_SECRET") {
		return WebSocketConfig{}
	}

	slog.Info("WebSocket plugin configuration loaded")
	return WebSocketConfig{
		Enabled:            true,
		WSURL:              os.Getenv("CENTRIFUGO_WS_URL"),
		TokenSecret:        os.Getenv("CENTRIFUGO_TOKEN_SECRET"),
		SubscriptionSecret: os.Getenv("CENTRIFUGO_SUBSCRIPTION_SECRET"),
	}
}
