package consumer

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/assanoff/skit/broker"
	"github.com/assanoff/skit/broker/rabbitmq"
)

// The consumer stores the message in history with the delivery routing key and
// the AMQP headers, minus those skit adds from the delivery properties, and
// never fails, so the message leaves the queue without a retry; the oldest one
// is dropped when the history is full.
func TestRecord(t *testing.T) {
	c := &consumerInstance{
		config: consumerConfig{
			Name:     "orders",
			Exchange: "orders",
			Queue:    "order_queue",
		},
	}
	msg := broker.Message{
		Data: []byte(`{"id": 1}`),
		Headers: map[string]string{
			"content-type":            "application/json",
			rabbitmq.RoutingKeyHeader: "order.created",
			"traceparent":             "00-abc",
		},
	}

	for range maxMessagesPerQueue + 1 {
		if err := c.record(t.Context(), msg); err != nil {
			t.Fatalf("record() = %v, want nil", err)
		}
	}

	if len(c.messages) != maxMessagesPerQueue {
		t.Fatalf("messages = %d, want %d", len(c.messages), maxMessagesPerQueue)
	}
	got := c.messages[0]
	if got.Exchange != "orders" || got.Queue != "order_queue" ||
		got.RoutingKey != "order.created" || got.Body != `{"id": 1}` {
		t.Errorf("message = %+v", got)
	}
	if !maps.Equal(got.Headers, map[string]any{"traceparent": "00-abc"}) {
		t.Errorf("headers = %v, want only the AMQP headers", got.Headers)
	}
}

// Recording does not wait on its context: a handler timeout of the consumer,
// or a consumer that stops, changes nothing, and the message still leaves the
// queue.
func TestRecordEndedContext(t *testing.T) {
	c := &consumerInstance{config: consumerConfig{Name: "orders"}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := c.record(ctx, broker.Message{Data: []byte("x")}); err != nil {
		t.Fatalf("record() = %v, want nil", err)
	}
	if len(c.messages) != 1 {
		t.Errorf("messages = %d, want the message recorded", len(c.messages))
	}
}

// A binary body is kept with U+FFFD in place of the bytes that are not UTF-8,
// so the history still encodes as a JSON answer.
func TestMessagesBinaryBody(t *testing.T) {
	c := &consumerInstance{config: consumerConfig{Name: "orders"}}
	if err := c.record(t.Context(), broker.Message{Data: []byte("ok\xff\xfe")}); err != nil {
		t.Fatal(err)
	}
	m := &Module{consumers: map[string]*consumerInstance{"orders": c}}

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/?consumer=orders", http.NoBody)
	m.getMessagesHandler(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body)
	}
	var got struct {
		Messages []Message `json:"messages"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 1 || got.Messages[0].Body != "ok\uFFFD" {
		t.Errorf("messages = %+v", got.Messages)
	}
}
