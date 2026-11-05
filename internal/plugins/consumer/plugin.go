package consumer

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/assanoff/skit/broker/rabbitmq"

	"github.com/assanoff/stend/internal/core"
)

// Plugin monitors RabbitMQ messages.
type Plugin struct {
	module *Module
	conn   *rabbitmq.Conn
}

// New creates a Consumer plugin on top of the shared RabbitMQ connection
// (skit broker/rabbitmq) taken from deps.
func New(conn *rabbitmq.Conn) *Plugin {
	return &Plugin{conn: conn}
}

func (p *Plugin) Name() string {
	return "consumer"
}

func (p *Plugin) DisplayName() string {
	return "Message Consumer"
}

func (p *Plugin) Description() string {
	return "Monitor and capture messages from RabbitMQ"
}

func (p *Plugin) Icon() string {
	return "📥"
}

func (p *Plugin) Initialize(config core.PluginConfig) error {
	if p.conn == nil {
		return fmt.Errorf("consumer: rabbitmq connection is required")
	}

	configFile, ok := config.Config["config_file"].(string)
	if !ok || configFile == "" {
		configFile = "consumer-config.yml"
	}

	module, err := newModule(p.conn, configFile)
	if err != nil {
		return fmt.Errorf("failed to initialize consumer: %w", err)
	}

	p.module = module
	slog.Info("Consumer plugin initialized successfully")
	return nil
}

// Install registers the routes with full paths through the transport seam (no router import).
func (p *Plugin) Install(handle func(pattern string, h http.Handler)) {
	handle("GET /api/consumer/messages", http.HandlerFunc(p.module.getMessagesHandler))
	handle("GET /api/consumer/status", http.HandlerFunc(p.module.getStatusHandler))
	handle("POST /api/consumer/clear", http.HandlerFunc(p.module.clearMessagesHandler))
}

func (p *Plugin) HasUI() bool {
	return false
}

func (p *Plugin) UIPath() string {
	return ""
}

func (p *Plugin) HealthCheck() error {
	if p.module == nil {
		return fmt.Errorf("consumer module not initialized")
	}
	return nil
}

func (p *Plugin) Close() error {
	if p.module != nil {
		return p.module.Close()
	}
	return nil
}
