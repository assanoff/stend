// Package consumer is the module of the sidecar that consumes RabbitMQ queues
// and keeps their last messages for the tests to read.
package consumer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/assanoff/skit/broker/rabbitmq"

	"github.com/assanoff/stend/internal/core"
	"github.com/assanoff/stend/internal/verbatim"
)

// Plugin records the messages of RabbitMQ queues.
type Plugin struct {
	conn *rabbitmq.Conn
	// consumers holds the consumers by name; Initialize fills it, and nothing
	// changes it after.
	consumers map[string]*consumerInstance
	cancel    context.CancelFunc
}

// New creates a Consumer plugin on top of the shared RabbitMQ connection
// (skit broker/rabbitmq) taken from deps, which owns and closes it.
func New(conn *rabbitmq.Conn) *Plugin {
	return &Plugin{conn: conn}
}

// Name returns the plugin name, the one of its routes.
func (p *Plugin) Name() string { return "consumer" }

// DisplayName returns the name shown to people.
func (p *Plugin) DisplayName() string { return "Message Consumer" }

// Description returns the plugin description.
func (p *Plugin) Description() string {
	return "Monitor and capture messages from RabbitMQ"
}

// Icon returns the plugin icon.
func (p *Plugin) Icon() string { return "📥" }

// Initialize starts a consumer for each one of the config file (config_file).
func (p *Plugin) Initialize(config core.PluginConfig) error {
	if p.conn == nil {
		return errors.New("no RabbitMQ connection")
	}

	configFile, _ := config.Config["config_file"].(string)
	consumers, err := loadConfig(cmp.Or(configFile, defaultConfigFile))
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background()) // Close ends it
	p.cancel = cancel
	p.consumers = make(map[string]*consumerInstance, len(consumers))
	for _, cfg := range consumers {
		if err := p.startConsumer(ctx, cfg); err != nil {
			_ = p.Close()
			return fmt.Errorf("start consumer %s: %w", cfg.Name, err)
		}
	}
	slog.Info("Consumer plugin initialized successfully")
	return nil
}

// startConsumer starts a skit broker/rabbitmq consumer: it declares a durable
// exchange of kind cfg.ExchangeType and a durable queue bound by the routing
// key, and stores every message in history. Recording never fails, so the
// message is acknowledged and leaves the queue at once, never retried: stend
// only observes the flow. No handler timeout is set: recording does not wait.
func (p *Plugin) startConsumer(ctx context.Context, cfg consumerConfig) error {
	instance := &consumerInstance{config: cfg}
	consumer, err := rabbitmq.NewConsumer(slog.Default(), p.conn, rabbitmq.ConsumerConfig{
		Queue:        cfg.Queue,
		Exchange:     cfg.Exchange,
		ExchangeKind: cfg.ExchangeType,
		RoutingKeys:  []string{cfg.RoutingKey},
		Name:         cfg.Name,
	}, instance.record, rabbitmq.WithEnvelope(verbatim.Envelope{}))
	if err != nil {
		return err
	}
	instance.consumer = consumer
	p.consumers[cfg.Name] = instance

	go func() {
		slog.Info("Consumer started",
			"name", cfg.Name,
			"exchange", cfg.Exchange,
			"queue", cfg.Queue,
			"routing_key", cfg.RoutingKey,
		)
		if err := consumer.Start(ctx); err != nil {
			slog.Error("Consumer stopped with error", "consumer", cfg.Name, "error", err)
			return
		}
		slog.Info("Consumer stopped", "consumer", cfg.Name)
	}()
	return nil
}

// Install registers the routes with full paths through the transport seam (no router import).
func (p *Plugin) Install(handle func(pattern string, h http.Handler)) {
	handle("GET /api/consumer/messages", http.HandlerFunc(p.messagesHandler))
	handle("GET /api/consumer/status", http.HandlerFunc(p.statusHandler))
	handle("POST /api/consumer/clear", http.HandlerFunc(p.clearHandler))
}

// HasUI reports whether the plugin has a UI.
func (p *Plugin) HasUI() bool { return false }

// UIPath returns the UI path.
func (p *Plugin) UIPath() string { return "" }

// HealthCheck is always fine: the plugin registers with its consumers started.
func (p *Plugin) HealthCheck() error { return nil }

// Close stops the consumers. The connection is shared, so it stays open.
func (p *Plugin) Close() error {
	p.cancel()
	for name, instance := range p.consumers {
		_ = instance.consumer.Stop(context.Background()) // it never fails
		slog.Info("Consumer closed", "consumer", name)
	}
	return nil
}
