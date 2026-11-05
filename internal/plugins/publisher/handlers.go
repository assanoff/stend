package publisher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/assanoff/skit/broker"
	"github.com/assanoff/skit/broker/rabbitmq"
	"github.com/assanoff/skit/rest"
)

type Module struct {
	publisher *rabbitmq.Publisher
}

type publishRequest struct {
	Exchange   string          `json:"exchange"`
	RoutingKey string          `json:"routing_key"`
	Payload    json.RawMessage `json:"payload"`
}

func (m *Module) Close() error {
	if m.publisher != nil {
		return m.publisher.Close()
	}
	return nil
}

// publishHandler is a net/http handler (skit router.HandleFunc transport layer).
func (m *Module) publishHandler(w http.ResponseWriter, r *http.Request) {
	req, err := decodePublishRequest(r.Body)
	if err != nil {
		slog.Warn("Invalid publish request", "error", err)
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": err.Error()}, http.StatusBadRequest))
		return
	}

	exchange := strings.TrimSpace(req.Exchange)
	routingKey := strings.TrimSpace(req.RoutingKey)

	if exchange == "" || routingKey == "" {
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": "exchange and routing_key must be provided"}, http.StatusBadRequest))
		return
	}

	if len(req.Payload) == 0 {
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": "payload must not be empty"}, http.StatusBadRequest))
		return
	}

	pctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	if err := m.publish(pctx, exchange, routingKey, req.Payload); err != nil {
		slog.Error("Failed to publish message", "error", err)
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": "failed to publish message"}, http.StatusInternalServerError))
		return
	}

	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]any{
		"status":      "published",
		"exchange":    exchange,
		"routing_key": routingKey,
		"bytes":       len(req.Payload),
	}))
}

func (m *Module) healthHandler(w http.ResponseWriter, r *http.Request) {
	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]string{"status": "ok"}))
}

// publish sends the payload as is (verbatim) to the exchange with routingKey
// through the skit broker/rabbitmq publisher in confirm mode: it waits for the
// broker acknowledgement, so nil means the message was durably accepted. The
// routing key is Message.Type (the publisher's default key). Exchange
// amq.default (rabbitmq.DefaultExchange) is the default exchange: the message
// goes to the queue named after the routing key.
func (m *Module) publish(ctx context.Context, exchange, routingKey string, payload []byte) error {
	if exchange == "" {
		return errors.New("exchange must not be empty")
	}
	if routingKey == "" {
		return errors.New("routing key must not be empty")
	}

	msg := broker.Message{
		Type:        routingKey,
		Topic:       exchange,
		ContentType: "application/json",
		Data:        payload,
	}
	if err := m.publisher.Publish(ctx, msg); err != nil {
		return fmt.Errorf("failed to publish message: %w", err)
	}

	slog.Info("Published message",
		"exchange", exchange,
		"routing_key", routingKey,
		"size", len(payload),
	)
	return nil
}

func decodePublishRequest(body io.Reader) (publishRequest, error) {
	dec := json.NewDecoder(body)

	var raw map[string]json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return publishRequest{}, fmt.Errorf("invalid JSON payload: %w", err)
	}

	if err := ensureEOF(dec); err != nil {
		return publishRequest{}, err
	}

	if len(raw) == 0 {
		return publishRequest{}, errors.New("request body is empty")
	}

	exchange, err := extractStringField(raw, "exchange", "EXCHANGE")
	if err != nil {
		return publishRequest{}, err
	}

	routingKey, err := extractStringField(raw, "routing_key", "ROUTING_KEY", "routingKey")
	if err != nil {
		return publishRequest{}, err
	}

	payloadRaw, ok := firstRawMessage(raw, "payload", "PAYLOAD")
	if !ok {
		return publishRequest{}, errors.New("payload field is required")
	}

	return publishRequest{
		Exchange:   exchange,
		RoutingKey: routingKey,
		Payload:    append(json.RawMessage(nil), payloadRaw...),
	}, nil
}

func ensureEOF(dec *json.Decoder) error {
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("unexpected additional JSON content")
	}
	return nil
}

func extractStringField(raw map[string]json.RawMessage, keys ...string) (string, error) {
	for _, key := range keys {
		if value, ok := raw[key]; ok {
			var out string
			if err := json.Unmarshal(value, &out); err != nil {
				return "", fmt.Errorf("field %s must be a string", key)
			}
			return strings.TrimSpace(out), nil
		}
	}
	return "", nil
}

func firstRawMessage(raw map[string]json.RawMessage, keys ...string) (json.RawMessage, bool) {
	for _, key := range keys {
		if value, ok := raw[key]; ok {
			return value, true
		}
	}
	return nil, false
}
