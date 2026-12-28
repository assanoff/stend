package consumer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/assanoff/skit/broker"
	"github.com/assanoff/skit/broker/rabbitmq"
	"github.com/assanoff/skit/rest"
	"go.yaml.in/yaml/v3"

	"github.com/assanoff/stend/internal/core"
)

// The defaults of a consumer in the config file.
const (
	defaultConfigFile   = "consumer-config.yml"
	defaultExchangeName = "exchange"
	defaultRoutingKey   = "routing.key"
	defaultQueueName    = "queue"
	defaultExchangeType = "direct"
)

// maxMessagesPerQueue bounds the history of a consumer; defaultLimit is the
// number of messages in an answer without ?limit=.
const (
	maxMessagesPerQueue = 1000
	defaultLimit        = 100
)

// consumerInstance is a running consumer with its history.
type consumerInstance struct {
	consumer *rabbitmq.Consumer
	config   consumerConfig

	mu       sync.RWMutex
	messages []message
	err      error // why it stopped
}

// run consumes with start, the Start of the consumer, until ctx ends, and
// keeps the error of a consumer that stopped before: the broker refused its
// exchange or its queue, or the connection is gone for good.
func (c *consumerInstance) run(ctx context.Context,
	start func(context.Context) error) {
	slog.Info("Consumer started",
		"name", c.config.Name,
		"exchange", c.config.Exchange,
		"queue", c.config.Queue,
		"routing_key", c.config.RoutingKey,
	)
	if err := start(ctx); err != nil {
		slog.Error("Consumer stopped with error",
			"consumer", c.config.Name, "error", err)
		c.mu.Lock()
		c.err = fmt.Errorf("consumer %s stopped: %w", c.config.Name, err)
		c.mu.Unlock()
		return
	}
	slog.Info("Consumer stopped", "consumer", c.config.Name)
}

// stopped returns why the consumer stopped, nil while it consumes.
func (c *consumerInstance) stopped() error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.err
}

// message is a recorded message, as the API answers it.
type message struct {
	Exchange   string         `json:"exchange"`
	Queue      string         `json:"queue"`
	RoutingKey string         `json:"routing_key"`
	Headers    map[string]any `json:"headers"`
	Body       string         `json:"body"`
	Timestamp  time.Time      `json:"timestamp"`
}

type fileConfig struct {
	Consumers []consumerConfig `yaml:"consumers"`
}

type consumerConfig struct {
	Name         string `yaml:"name"`
	Exchange     string `yaml:"exchange"`
	RoutingKey   string `yaml:"routing_key"`
	Queue        string `yaml:"queue"`
	ExchangeType string `yaml:"exchange_type"`
}

func (c *consumerConfig) applyDefaults() {
	c.Exchange = cmp.Or(c.Exchange, defaultExchangeName)
	c.RoutingKey = cmp.Or(c.RoutingKey, defaultRoutingKey)
	c.Queue = cmp.Or(c.Queue, defaultQueueName)
	c.Name = cmp.Or(c.Name, c.Exchange+":"+c.Queue)
	c.ExchangeType = cmp.Or(c.ExchangeType, defaultExchangeType)
}

// record stores the message in the consumer history; the oldest one is
// dropped when the history is full. It never fails: the message leaves the
// queue.
func (c *consumerInstance) record(_ context.Context, msg broker.Message) error {
	c.mu.Lock()
	c.messages = append(c.messages, message{
		Exchange:   c.config.Exchange,
		Queue:      c.config.Queue,
		RoutingKey: msg.Headers[rabbitmq.RoutingKeyHeader],
		Headers:    amqpHeaders(msg.Headers),
		// A JSON string holds UTF-8 only: binary bytes become U+FFFD.
		Body:      strings.ToValidUTF8(string(msg.Data), "\uFFFD"),
		Timestamp: time.Now(),
	})
	if len(c.messages) > maxMessagesPerQueue {
		c.messages = c.messages[1:]
	}
	c.mu.Unlock()

	slog.Debug("Message received",
		"consumer", c.config.Name,
		"exchange", c.config.Exchange,
		"queue", c.config.Queue,
	)
	return nil
}

// last returns the last n messages, an empty list when there are none.
func (c *consumerInstance) last(n int) []message {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]message{}, c.messages[max(0, len(c.messages)-n):]...)
}

// count returns the number of messages in the history.
func (c *consumerInstance) count() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.messages)
}

// clear drops the history.
func (c *consumerInstance) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.messages = nil
}

// messagesHandler answers with the last messages of ?consumer=, or of every
// consumer without it; with 500 when one of them has stopped: an empty list
// would say that nothing was published.
func (p *Plugin) messagesHandler(w http.ResponseWriter, r *http.Request) {
	limit, err := parseLimit(r.URL.Query().Get("limit"))
	if err != nil {
		core.RespondError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	if name := r.URL.Query().Get("consumer"); name != "" {
		instance, ok := p.consumers[name]
		if !ok {
			notFound(w, r, name)
			return
		}
		if err := instance.stopped(); err != nil {
			core.RespondError(w, r, http.StatusInternalServerError, err.Error())
			return
		}
		messages := instance.last(limit)
		_ = rest.Respond(r.Context(), w, rest.JSON(map[string]any{
			"consumer": name,
			"messages": messages,
			"count":    len(messages),
		}))
		return
	}

	if err := p.HealthCheck(); err != nil {
		core.RespondError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	all := make(map[string]any, len(p.consumers))
	for name, instance := range p.consumers {
		messages := instance.last(limit)
		all[name] = map[string]any{"messages": messages, "count": len(messages)}
	}
	_ = rest.Respond(r.Context(), w, rest.JSON(all))
}

// statusHandler answers with the settings of the consumers and the size of
// their histories.
func (p *Plugin) statusHandler(w http.ResponseWriter, r *http.Request) {
	if err := p.HealthCheck(); err != nil {
		core.RespondError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	status := make(map[string]any, len(p.consumers))
	for name, instance := range p.consumers {
		status[name] = map[string]any{
			"exchange":      instance.config.Exchange,
			"queue":         instance.config.Queue,
			"routing_key":   instance.config.RoutingKey,
			"message_count": instance.count(),
		}
	}
	_ = rest.Respond(r.Context(), w, rest.JSON(status))
}

// clearHandler drops the messages of ?consumer=, or of every consumer
// without it.
func (p *Plugin) clearHandler(w http.ResponseWriter, r *http.Request) {
	if name := r.URL.Query().Get("consumer"); name != "" {
		instance, ok := p.consumers[name]
		if !ok {
			notFound(w, r, name)
			return
		}
		instance.clear()
		_ = rest.Respond(r.Context(), w, rest.JSON(map[string]string{
			"status":   "cleared",
			"consumer": name,
		}))
		return
	}

	for name, instance := range p.consumers {
		instance.clear()
		slog.Info("Messages cleared", "consumer", name)
	}
	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]string{"status": "all cleared"}))
}

// notFound answers a request for a consumer the config does not have.
func notFound(w http.ResponseWriter, r *http.Request, name string) {
	core.RespondError(w, r, http.StatusNotFound, fmt.Sprintf("consumer %s not found", name))
}

// loadConfig reads the consumers of the config file at path: one at least,
// with different names.
func loadConfig(path string) ([]consumerConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read consumer config: %w", err)
	}
	var cfg fileConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse consumer config %s: %w", path, err)
	}
	if len(cfg.Consumers) == 0 {
		return nil, fmt.Errorf("no consumers in %s", path)
	}

	seen := make(map[string]bool, len(cfg.Consumers))
	for i := range cfg.Consumers {
		c := &cfg.Consumers[i]
		c.applyDefaults()
		if seen[c.Name] {
			return nil, fmt.Errorf("duplicate consumer name in %s: %s", path, c.Name)
		}
		seen[c.Name] = true
	}
	return cfg.Consumers, nil
}

// amqpHeaders returns the AMQP message headers, without content-type and
// routing-key, which skit adds from the delivery properties. skit returns only
// string headers.
func amqpHeaders(headers map[string]string) map[string]any {
	var result map[string]any // nil, null in JSON, without headers
	for key, value := range headers {
		if key == "content-type" || key == rabbitmq.RoutingKeyHeader {
			continue
		}
		if result == nil {
			result = make(map[string]any, len(headers))
		}
		result[key] = value
	}
	return result
}

// parseLimit reads ?limit=, a positive number, capped at the history size.
func parseLimit(s string) (int, error) {
	if s == "" {
		return defaultLimit, nil
	}
	limit, err := strconv.Atoi(s)
	if err != nil {
		return 0, errors.New("invalid limit value")
	}
	if limit <= 0 {
		return 0, errors.New("limit must be positive")
	}
	return min(limit, maxMessagesPerQueue), nil
}
