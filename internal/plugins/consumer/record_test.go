package consumer

import (
	"maps"
	"testing"

	"github.com/assanoff/skit/broker"
	"github.com/assanoff/skit/broker/rabbitmq"
)

// The consumer stores the message in history with the delivery routing key and
// the AMQP headers, minus those skit adds from the delivery properties, and
// removes it from the queue without a retry; the oldest one is dropped when
// the history is full.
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
		if got := c.record(t.Context(), msg); got != broker.Discard {
			t.Fatalf("record() = %v, want Discard", got)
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
