package verbatim

import (
	"bytes"
	"testing"

	"github.com/assanoff/skit/broker"
)

// The body goes on the wire exactly as it is in the message, the content type
// in content-type; delivery returns the same body and the same type.
func TestEnvelope(t *testing.T) {
	data := []byte(`{"specversion": "1.0", "data": {"idempotency_key": "k"}}`)
	body, headers, err := Envelope{}.Marshal(broker.Message{
		Type:        "order.created",
		ContentType: "application/json",
		Data:        data,
	})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	if !bytes.Equal(body, data) || headers["content-type"] != "application/json" || len(headers) != 1 {
		t.Errorf("Marshal() = %s, %v; want the data as is and its content type", body, headers)
	}

	m, err := Envelope{}.Unmarshal(body, map[string]string{
		"content-type": "application/json",
		"traceparent":  "00-abc",
	})
	if err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !bytes.Equal(m.Data, data) || m.ContentType != "application/json" {
		t.Errorf("Unmarshal() = %+v, want the body as is and its content type", m)
	}
}
