package consumer

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/assanoff/skit/broker"
	"github.com/assanoff/skit/broker/rabbitmq"
	"github.com/assanoff/skit/rest"
	"gopkg.in/yaml.v3"

	"github.com/assanoff/stend/internal/verbatim"
)

const (
	defaultExchangeName = "exchange"
	defaultRoutingKey   = "routing.key"
	defaultQueueName    = "queue"
	maxMessagesPerQueue = 1000
)

type Module struct {
	conn      *rabbitmq.Conn
	consumers map[string]*consumerInstance
	mu        sync.RWMutex
	ctx       context.Context
	cancel    context.CancelFunc
}

type consumerInstance struct {
	consumer *rabbitmq.Consumer
	messages []Message
	mu       sync.RWMutex
	config   consumerConfig
}

type Message struct {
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
	if c.Exchange == "" {
		c.Exchange = defaultExchangeName
	}
	if c.RoutingKey == "" {
		c.RoutingKey = defaultRoutingKey
	}
	if c.Queue == "" {
		c.Queue = defaultQueueName
	}
	if c.Name == "" {
		c.Name = fmt.Sprintf("%s:%s", c.Exchange, c.Queue)
	}
	if c.ExchangeType == "" {
		c.ExchangeType = "direct"
	}
}

// newModule builds the module on top of the shared RabbitMQ connection from
// deps (skit broker/rabbitmq). The connection is NOT created or closed here:
// deps/closer owns it.
func newModule(conn *rabbitmq.Conn, configFile string) (*Module, error) {
	consumerConfigs, err := loadConsumerConfigFromFile(configFile)
	if err != nil {
		return nil, fmt.Errorf("failed to load consumer config: %w", err)
	}

	if len(consumerConfigs) == 0 {
		return nil, fmt.Errorf("at least one consumer must be specified in consumer-config.yml")
	}

	ctx, cancel := context.WithCancel(context.Background())

	module := &Module{
		conn:      conn,
		consumers: make(map[string]*consumerInstance),
		ctx:       ctx,
		cancel:    cancel,
	}

	for _, consumerCfg := range consumerConfigs {
		if err := module.startConsumer(consumerCfg); err != nil {
			module.Close()
			return nil, fmt.Errorf("failed to start consumer %s: %w", consumerCfg.Name, err)
		}
	}

	slog.Info("Consumer module initialized successfully")
	return module, nil
}

// startConsumer starts a skit broker/rabbitmq consumer: it declares a durable
// exchange of kind cfg.ExchangeType and a durable queue bound by the routing
// key, and stores every message in history. Recording never fails, so the
// message is acknowledged and leaves the queue at once, never retried: stend
// only observes the flow. No handler timeout is set: recording does not wait.
func (m *Module) startConsumer(cfg consumerConfig) error {
	instance := &consumerInstance{
		messages: make([]Message, 0, maxMessagesPerQueue),
		config:   cfg,
	}
	consumer, err := rabbitmq.NewConsumer(slog.Default(), m.conn, rabbitmq.ConsumerConfig{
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

	m.mu.Lock()
	m.consumers[cfg.Name] = instance
	m.mu.Unlock()

	go func() {
		slog.Info("Consumer started",
			"name", cfg.Name,
			"exchange", cfg.Exchange,
			"queue", cfg.Queue,
			"routing_key", cfg.RoutingKey,
		)
		if err := consumer.Start(m.ctx); err != nil {
			slog.Error("Consumer stopped with error", "consumer", cfg.Name, "error", err)
			return
		}
		slog.Info("Consumer stopped", "consumer", cfg.Name)
	}()

	return nil
}

// record stores the message in the consumer history; the oldest one is
// dropped when the history is full. It never fails: the message leaves the
// queue.
func (c *consumerInstance) record(_ context.Context, msg broker.Message) error {
	c.mu.Lock()
	c.messages = append(c.messages, Message{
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

func (m *Module) Close() error {
	m.cancel()

	m.mu.Lock()
	defer m.mu.Unlock()

	for name, instance := range m.consumers {
		if instance.consumer != nil {
			_ = instance.consumer.Stop(context.Background())
			slog.Info("Consumer closed", "consumer", name)
		}
	}

	// The connection is shared (deps/closer), so it is NOT closed here.
	return nil
}

func (m *Module) getMessagesHandler(w http.ResponseWriter, r *http.Request) {
	consumerName := r.URL.Query().Get("consumer")
	limitStr := r.URL.Query().Get("limit")

	limit := 100
	if limitStr != "" {
		var err error
		limit, err = parseLimit(limitStr)
		if err != nil {
			_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": err.Error()}, http.StatusBadRequest))
			return
		}
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if consumerName != "" {
		instance, ok := m.consumers[consumerName]
		if !ok {
			_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": fmt.Sprintf("consumer %s not found", consumerName)}, http.StatusNotFound))
			return
		}

		instance.mu.RLock()
		messages := getLastN(instance.messages, limit)
		instance.mu.RUnlock()

		_ = rest.Respond(r.Context(), w, rest.JSON(map[string]any{
			"consumer": consumerName,
			"messages": messages,
			"count":    len(messages),
		}))
		return
	}

	allMessages := make(map[string]any)
	for name, instance := range m.consumers {
		instance.mu.RLock()
		messages := getLastN(instance.messages, limit)
		instance.mu.RUnlock()

		allMessages[name] = map[string]any{
			"messages": messages,
			"count":    len(messages),
		}
	}

	_ = rest.Respond(r.Context(), w, rest.JSON(allMessages))
}

func (m *Module) getStatusHandler(w http.ResponseWriter, r *http.Request) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	status := make(map[string]any)
	for name, instance := range m.consumers {
		instance.mu.RLock()
		messageCount := len(instance.messages)
		instance.mu.RUnlock()

		status[name] = map[string]any{
			"exchange":      instance.config.Exchange,
			"queue":         instance.config.Queue,
			"routing_key":   instance.config.RoutingKey,
			"message_count": messageCount,
		}
	}

	_ = rest.Respond(r.Context(), w, rest.JSON(status))
}

func (m *Module) clearMessagesHandler(w http.ResponseWriter, r *http.Request) {
	consumerName := r.URL.Query().Get("consumer")

	m.mu.RLock()
	defer m.mu.RUnlock()

	if consumerName != "" {
		instance, ok := m.consumers[consumerName]
		if !ok {
			_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": fmt.Sprintf("consumer %s not found", consumerName)}, http.StatusNotFound))
			return
		}

		instance.mu.Lock()
		instance.messages = make([]Message, 0, maxMessagesPerQueue)
		instance.mu.Unlock()

		_ = rest.Respond(r.Context(), w, rest.JSON(map[string]string{
			"status":   "cleared",
			"consumer": consumerName,
		}))
		return
	}

	for name, instance := range m.consumers {
		instance.mu.Lock()
		instance.messages = make([]Message, 0, maxMessagesPerQueue)
		instance.mu.Unlock()
		slog.Info("Messages cleared", "consumer", name)
	}

	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]string{"status": "all cleared"}))
}

func loadConsumerConfigFromFile(path string) ([]consumerConfig, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil, fmt.Errorf("config file %s not found", path)
	}

	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read config file: %w", err)
	}

	var cfg fileConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config file: %w", err)
	}

	if len(cfg.Consumers) == 0 {
		return nil, fmt.Errorf("consumers list is empty")
	}

	seenNames := make(map[string]struct{}, len(cfg.Consumers))
	for i := range cfg.Consumers {
		cfg.Consumers[i].applyDefaults()
		if _, exists := seenNames[cfg.Consumers[i].Name]; exists {
			return nil, fmt.Errorf("duplicate consumer name: %s", cfg.Consumers[i].Name)
		}
		seenNames[cfg.Consumers[i].Name] = struct{}{}
	}

	return cfg.Consumers, nil
}

// amqpHeaders returns the AMQP message headers, without content-type and
// routing-key, which skit adds from the delivery properties. skit returns only
// string headers.
func amqpHeaders(headers map[string]string) map[string]any {
	result := make(map[string]any, len(headers))
	for key, value := range headers {
		if key == "content-type" || key == rabbitmq.RoutingKeyHeader {
			continue
		}
		result[key] = value
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func getLastN(messages []Message, n int) []Message {
	if len(messages) <= n {
		return messages
	}
	return messages[len(messages)-n:]
}

func parseLimit(s string) (int, error) {
	var limit int
	if err := json.Unmarshal([]byte(s), &limit); err != nil {
		return 0, fmt.Errorf("invalid limit value")
	}
	if limit <= 0 {
		return 0, fmt.Errorf("limit must be positive")
	}
	if limit > maxMessagesPerQueue {
		limit = maxMessagesPerQueue
	}
	return limit, nil
}
