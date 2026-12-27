// Package publisher is the module of the sidecar that publishes the messages of
// the tests to RabbitMQ.
package publisher

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/assanoff/skit/broker/rabbitmq"

	"github.com/assanoff/stend/internal/core"
	"github.com/assanoff/stend/internal/verbatim"
)

// Plugin publishes messages to RabbitMQ.
type Plugin struct {
	conn      *rabbitmq.Conn
	publisher *rabbitmq.Publisher
}

// New creates a Publisher plugin on top of the shared RabbitMQ connection
// (skit broker/rabbitmq) taken from deps.
func New(conn *rabbitmq.Conn) *Plugin {
	return &Plugin{conn: conn}
}

// Name returns the plugin name, the one of its routes.
func (p *Plugin) Name() string { return "publisher" }

// DisplayName returns the name shown to people.
func (p *Plugin) DisplayName() string { return "Message Publisher" }

// Description returns the plugin description.
func (p *Plugin) Description() string {
	return "Publish messages to RabbitMQ exchanges"
}

// Icon returns the plugin icon.
func (p *Plugin) Icon() string { return "📤" }

// Initialize creates a skit broker/rabbitmq publisher on top of the shared
// connection. Confirm mode gives at-least-once delivery: Publish returns nil
// only after the broker acknowledges the message. The envelope is verbatim: the
// body goes out exactly as the test provided it, without CloudEvents. Exchange
// and routing key are set per publish from the request; the topology (exchange
// declaration) is owned by the consumers (the app), not by the producer.
func (p *Plugin) Initialize(core.PluginConfig) error {
	if p.conn == nil {
		return errors.New("no RabbitMQ connection")
	}

	pub, err := rabbitmq.NewPublisher(p.conn, rabbitmq.PublisherConfig{Source: "stend"},
		rabbitmq.WithEnvelope(verbatim.Envelope{}))
	if err != nil {
		return fmt.Errorf("create the publisher: %w", err)
	}

	p.publisher = pub
	slog.Info("Publisher plugin initialized successfully")
	return nil
}

// Install registers the routes with full paths through the given transport
// seam (a plain func type), so the module depends only on net/http, not on
// the router.
func (p *Plugin) Install(handle func(pattern string, h http.Handler)) {
	handle("POST /api/publisher/publish", http.HandlerFunc(p.publishHandler))
	handle("GET /api/publisher/health", http.HandlerFunc(p.healthHandler))
}

// HasUI reports whether the plugin has a UI.
func (p *Plugin) HasUI() bool { return false }

// UIPath returns the UI path.
func (p *Plugin) UIPath() string { return "" }

// HealthCheck is always fine: the plugin registers with a publisher only.
func (p *Plugin) HealthCheck() error { return nil }

// Close closes the publisher. The connection is shared, so it stays open.
func (p *Plugin) Close() error { return p.publisher.Close() }
