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
	"github.com/assanoff/skit/rest"

	"github.com/assanoff/stend/internal/core"
)

// publishTimeout bounds a publish, with the broker's acknowledgement.
const publishTimeout = 5 * time.Second

// publishRequest is a message to publish: payload is the JSON of the body as is.
type publishRequest struct {
	exchange, routingKey string
	payload              []byte
}

// publishHandler publishes the message of the body and answers once the broker
// has it.
func (p *Plugin) publishHandler(w http.ResponseWriter, r *http.Request) {
	req, err := decodePublishRequest(r.Body)
	if err != nil {
		slog.Warn("Invalid publish request", "error", err)
		core.RespondError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	if req.exchange == "" || req.routingKey == "" {
		core.RespondError(w, r, http.StatusBadRequest, "exchange and routing_key must be provided")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), publishTimeout)
	defer cancel()
	if err := p.publish(ctx, req); err != nil {
		slog.Error("Failed to publish message", "error", err)
		core.RespondError(w, r, http.StatusInternalServerError, "failed to publish message")
		return
	}

	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]any{
		"status":      "published",
		"exchange":    req.exchange,
		"routing_key": req.routingKey,
		"bytes":       len(req.payload),
	}))
}

// healthHandler answers that the publisher is there.
func (p *Plugin) healthHandler(w http.ResponseWriter, r *http.Request) {
	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]string{"status": "ok"}))
}

// publish sends the payload as is (verbatim) to the exchange with the routing
// key through the skit broker/rabbitmq publisher in confirm mode: it waits for
// the broker acknowledgement, so nil means the message was durably accepted. The
// routing key is Message.Type (the publisher's default key). Exchange
// amq.default (rabbitmq.DefaultExchange) is the default exchange: the message
// goes to the queue named after the routing key.
func (p *Plugin) publish(ctx context.Context, req publishRequest) error {
	err := p.publisher.Publish(ctx, broker.Message{
		Type:        req.routingKey,
		Topic:       req.exchange,
		ContentType: "application/json",
		Data:        req.payload,
	})
	if err != nil {
		return err
	}
	slog.Info("Published message",
		"exchange", req.exchange,
		"routing_key", req.routingKey,
		"size", len(req.payload),
	)
	return nil
}

// decodePublishRequest reads one JSON object with the fields of a publish; each
// has the spellings that requests use.
func decodePublishRequest(body io.Reader) (publishRequest, error) {
	dec := json.NewDecoder(body)

	var raw map[string]json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return publishRequest{}, fmt.Errorf("invalid JSON payload: %w", err)
	}

	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return publishRequest{}, errors.New("unexpected additional JSON content")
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

	_, payload, ok := firstField(raw, "payload", "PAYLOAD")
	if !ok {
		return publishRequest{}, errors.New("payload field is required")
	}

	return publishRequest{exchange: exchange, routingKey: routingKey, payload: payload}, nil
}

// extractStringField returns the string of the first of keys in raw, trimmed;
// "" when it has none of them.
func extractStringField(raw map[string]json.RawMessage, keys ...string) (string, error) {
	key, value, ok := firstField(raw, keys...)
	if !ok {
		return "", nil
	}
	var out string
	if err := json.Unmarshal(value, &out); err != nil {
		return "", fmt.Errorf("field %s must be a string", key)
	}
	return strings.TrimSpace(out), nil
}

// firstField returns the first of keys that raw has, with its value.
func firstField(raw map[string]json.RawMessage, keys ...string) (key string, value json.RawMessage, ok bool) {
	for _, key := range keys {
		if value, ok := raw[key]; ok {
			return key, value, true
		}
	}
	return "", nil, false
}
