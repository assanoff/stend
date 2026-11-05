package publisher

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/assanoff/skit/broker/rabbitmq"

	"github.com/assanoff/stend/internal/core"
	"github.com/assanoff/stend/internal/verbatim"
)

// Plugin publishes messages to RabbitMQ.
type Plugin struct {
	module *Module
	conn   *rabbitmq.Conn
}

// New creates a Publisher plugin on top of the shared RabbitMQ connection
// (skit broker/rabbitmq) taken from deps.
func New(conn *rabbitmq.Conn) *Plugin {
	return &Plugin{conn: conn}
}

// Name returns the plugin name
func (p *Plugin) Name() string {
	return "publisher"
}

// DisplayName returns the display name
func (p *Plugin) DisplayName() string {
	return "Message Publisher"
}

// Description returns the plugin description
func (p *Plugin) Description() string {
	return "Publish messages to RabbitMQ exchanges"
}

// Icon returns the plugin icon
func (p *Plugin) Icon() string {
	return "📤"
}

// Initialize creates a skit broker/rabbitmq publisher on top of the shared
// connection. Confirm mode gives at-least-once delivery: Publish returns nil
// only after the broker acknowledges the message. The envelope is verbatim: the
// body goes out exactly as the test provided it, without CloudEvents. Exchange
// and routing key are set per publish from the request; the topology (exchange
// declaration) is owned by the consumers (the app), not by the producer.
func (p *Plugin) Initialize(_ core.PluginConfig) error {
	if p.conn == nil {
		return fmt.Errorf("publisher: rabbitmq connection is required")
	}

	pub, err := rabbitmq.NewPublisher(p.conn, rabbitmq.PublisherConfig{Source: "stend"},
		rabbitmq.WithEnvelope(verbatim.Envelope{}))
	if err != nil {
		return fmt.Errorf("failed to create publisher: %w", err)
	}

	p.module = &Module{publisher: pub}

	slog.Info("Publisher plugin initialized successfully")
	return nil
}

// Install registers the routes with full paths through the given transport
// seam (a plain func type), so the module depends only on net/http, not on
// the router.
func (p *Plugin) Install(handle func(pattern string, h http.Handler)) {
	handle("POST /api/publisher/publish", http.HandlerFunc(p.module.publishHandler))
	handle("GET /api/publisher/health", http.HandlerFunc(p.module.healthHandler))
}

// HasUI reports whether the plugin has a UI
func (p *Plugin) HasUI() bool {
	return false
}

// UIPath returns the UI path
func (p *Plugin) UIPath() string {
	return ""
}

// HealthCheck checks the plugin state
func (p *Plugin) HealthCheck() error {
	if p.module == nil || p.module.publisher == nil {
		return fmt.Errorf("publisher not initialized")
	}
	return nil
}

// Close closes the connection
func (p *Plugin) Close() error {
	if p.module != nil {
		return p.module.Close()
	}
	return nil
}
