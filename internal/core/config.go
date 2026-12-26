package core

import (
	"os"

	"log/slog"

	skitconfig "github.com/assanoff/skit/config"
)

// Options are stend's global settings: flags+env+dotenv through a single
// go-flags tag (the skit idiom; internal/cli parses them with skit `config`).
// Embedded into the CLI Opts as the serve surface. Plugin infrastructure
// configuration is loaded separately from the environment and optional `*.env`
// files (postgres.env/rabbitmq.env/centrifugo.env/grpc.env) — see
// loadPluginsConfig.
type Options struct {
	Port         int    `long:"port"          env:"STEND_PORT"          default:"8081" description:"HTTP server port (admin + API)"`
	LogLevel     string `long:"log-level"     env:"STEND_LOG_LEVEL"     default:"info" description:"log level: debug|info|warn|error"`
	MocksDir     string `long:"mocks-dir"     env:"STEND_MOCKS_DIR"     description:"mock persistence directory (default: sessions)"`
	InitialMocks string `long:"initial-mocks" env:"STEND_INITIAL_MOCKS" description:"initial mocks file"`
	Workspace    string `long:"workspace"     env:"STEND_WORKSPACE"     description:"workspace root: dir with per-service test bundles (default: cwd). Single dir with tests/ = one service."`
}

// Config holds the global application configuration
type Config struct {
	// Port is the HTTP server port (admin UI and API)
	Port int

	// LogLevel is the log level
	LogLevel string

	// Workspace is the workspace root: a directory with per-service test bundles
	// (empty → cwd).
	Workspace string

	// Plugins is the plugin configuration
	Plugins PluginsConfig
}

// PluginsConfig holds the configuration of all plugins
type PluginsConfig struct {
	MockServer MockServerConfig
	Querier    QuerierConfig
	Publisher  PublisherConfig
	Consumer   ConsumerConfig
	WebSocket  WebSocketConfig
	Docker     DockerConfig
	GRPC       GRPCConfig
}

// MockServerConfig is the MockServer plugin configuration
type MockServerConfig struct {
	Enabled          bool
	MockPort         int
	HistoryRetention int
	PersistenceDir   string
	InitialMocksFile string
}

// QuerierConfig is the Querier plugin configuration
type QuerierConfig struct {
	Enabled bool
	Host    string
	Port    string
	User    string
	Pass    string
	Name    string
}

// PublisherConfig is the Publisher plugin configuration
type PublisherConfig struct {
	Enabled  bool
	Host     string
	Port     string
	User     string
	Password string
}

// ConsumerConfig is the Consumer plugin configuration
type ConsumerConfig struct {
	Enabled    bool
	Host       string
	Port       string
	User       string
	Password   string
	ConfigFile string
}

// WebSocketConfig is the WebSocket plugin configuration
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
func LoadConfig(opts Options) (*Config, error) {
	config := &Config{
		Port:      opts.Port,
		LogLevel:  opts.LogLevel,
		Workspace: opts.Workspace,
	}

	// Load the plugin configuration
	config.Plugins = loadPluginsConfig(opts)

	return config, nil
}

func loadPluginsConfig(opts Options) PluginsConfig {
	plugins := PluginsConfig{}

	// MockServer is always enabled
	persistenceDir := "sessions"
	if opts.MocksDir != "" {
		persistenceDir = opts.MocksDir
	}
	plugins.MockServer = MockServerConfig{
		Enabled:          true,
		MockPort:         8080,
		HistoryRetention: 0,
		PersistenceDir:   persistenceDir,
		InitialMocksFile: opts.InitialMocks,
	}

	// Querier - loaded from postgres.env or the environment
	if querierCfg := loadQuerierConfig(); querierCfg != nil {
		plugins.Querier = *querierCfg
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

	// WebSocket - loaded from centrifugo.env
	if wsCfg := loadCentrifugoConfig(); wsCfg != nil {
		plugins.WebSocket = *wsCfg
	}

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
	return GRPCConfig{Enabled: true, Target: target,
		Descriptors: os.Getenv("GRPC_DESCRIPTORS")}
}

// loadDockerConfig enables the Docker plugin only if the test environment gave
// stend the name of its compose project and the Docker socket.
func loadDockerConfig() DockerConfig {
	project := os.Getenv("STEND_DOCKER_PROJECT")
	if project == "" {
		slog.Debug("STEND_DOCKER_PROJECT not set, docker plugin disabled")
		return DockerConfig{}
	}
	socket := os.Getenv("STEND_DOCKER_SOCKET")
	if socket == "" {
		socket = "/var/run/docker.sock"
	}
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

// warnIncomplete logs msg with those of the variables keys that are not set,
// when the module looks meant to be on: its envFile is there, or one of them
// is set.
func warnIncomplete(msg, envFile string, keys ...string) {
	var missing []string
	for _, k := range keys {
		if os.Getenv(k) == "" {
			missing = append(missing, k)
		}
	}
	if _, err := os.Stat(envFile); err != nil && len(missing) == len(keys) {
		return
	}
	slog.Warn(msg, "file", envFile, "missing", missing)
}

// loadQuerierConfig enables the querier when all its variables are set, in
// postgres.env or in the environment.
func loadQuerierConfig() *QuerierConfig {
	const envFile = "postgres.env"
	if err := skitconfig.LoadDotenv(envFile); err != nil {
		slog.Warn("Failed to load querier config", "file", envFile, "error", err)
		return nil
	}

	cfg := &QuerierConfig{
		Enabled: true,
		Host:    os.Getenv("DB_HOST"),
		Port:    os.Getenv("DB_PORT"),
		User:    os.Getenv("DB_USER"),
		Pass:    os.Getenv("DB_PASS"),
		Name:    os.Getenv("DB_NAME"),
	}

	if cfg.Host == "" || cfg.Port == "" || cfg.User == "" || cfg.Pass == "" || cfg.Name == "" {
		warnIncomplete("Querier config incomplete, plugin disabled", envFile,
			"DB_HOST", "DB_PORT", "DB_USER", "DB_PASS", "DB_NAME")
		return nil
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

	cfg := &rabbitMQConfig{
		Host:     os.Getenv("EVENTSOURCE_HOST"),
		Port:     os.Getenv("EVENTSOURCE_PORT"),
		User:     os.Getenv("EVENTSOURCE_USER"),
		Password: os.Getenv("EVENTSOURCE_PASSWORD"),
	}

	if cfg.Host == "" || cfg.Port == "" || cfg.User == "" || cfg.Password == "" {
		warnIncomplete("RabbitMQ config incomplete, plugins disabled", envFile,
			"EVENTSOURCE_HOST", "EVENTSOURCE_PORT", "EVENTSOURCE_USER",
			"EVENTSOURCE_PASSWORD")
		return nil
	}

	slog.Info("RabbitMQ plugins configuration loaded", "host", cfg.Host)
	return cfg
}

func loadCentrifugoConfig() *WebSocketConfig {
	envFile := "centrifugo.env"
	if _, err := os.Stat(envFile); os.IsNotExist(err) {
		slog.Debug("Centrifugo config file not found, plugin disabled", "file", envFile)
		return nil
	}

	if err := skitconfig.LoadDotenv(envFile); err != nil {
		slog.Warn("Failed to load Centrifugo config", "file", envFile, "error", err)
		return nil
	}

	cfg := &WebSocketConfig{
		Enabled:            true,
		WSURL:              os.Getenv("CENTRIFUGO_WS_URL"),
		TokenSecret:        os.Getenv("CENTRIFUGO_TOKEN_SECRET"),
		SubscriptionSecret: os.Getenv("CENTRIFUGO_SUBSCRIPTION_SECRET"),
	}

	if cfg.WSURL == "" || cfg.TokenSecret == "" || cfg.SubscriptionSecret == "" {
		slog.Warn("Centrifugo config incomplete, plugin disabled")
		return nil
	}

	slog.Info("WebSocket plugin configuration loaded")
	return cfg
}
