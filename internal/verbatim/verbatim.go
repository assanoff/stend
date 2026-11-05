// Package verbatim is a skit broker envelope without wrapping, for stend's
// publisher and consumer: a test sends and reads the message body exactly as
// it is on the wire, not the CloudEvents that broker wraps it in by default.
package verbatim

import "github.com/assanoff/skit/broker"

// contentType is the header the envelope passes the content type in:
// RabbitMQ carries it in the content_type property.
const contentType = "content-type"

// Envelope puts Message.Data on the wire as is and the content type into
// content_type; on delivery it returns the body as Message.Data.
type Envelope struct{}

var _ broker.Envelope = Envelope{}

// Marshal returns the message body and its content type.
func (Envelope) Marshal(m broker.Message) ([]byte, map[string]string, error) {
	return m.Data, map[string]string{contentType: m.ContentType}, nil
}

// Unmarshal returns a message with the delivery body and its content type.
func (Envelope) Unmarshal(body []byte, headers map[string]string) (broker.Message, error) {
	return broker.Message{
		ContentType: headers[contentType],
		Data:        body,
	}, nil
}
