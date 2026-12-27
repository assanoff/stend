package publisher

import "github.com/assanoff/stend/internal/ui/apidocs"

var _ apidocs.Documented = (*Plugin)(nil)

// APIDoc returns the publisher docs metadata for the /api/docs page.
func (p *Plugin) APIDoc() apidocs.Group {
	return apidocs.Group{
		Module: "publisher",
		Title:  "Publisher — RabbitMQ",
		Routes: []apidocs.Route{
			{
				Method:      "POST",
				Path:        "/api/publisher/publish",
				Anchor:      "publisher-publish",
				Desc:        "Publish a message to the broker. The payload is sent verbatim (no CloudEvents envelope), exchange and routing key are per publish; the response comes after the broker acknowledges it.",
				ParamsLabel: "Body",
				ParamsHead:  "Field",
				Params: []apidocs.Param{
					{Name: "exchange", Type: "string", Desc: "exchange name; amq.default is the default exchange: the message goes to the queue named routing_key", Required: true},
					{Name: "routing_key", Type: "string", Desc: "routing key", Required: true},
					{Name: "payload", Type: "object", Desc: "message body (JSON, sent as is)", Required: true},
				},
				RespType: "PublishResult",
				RespDesc: "{status:\"published\", exchange, routing_key, bytes}",
				ReqExample: `curl -X POST http://localhost:8081/api/publisher/publish \
  -H 'Content-Type: application/json' \
  -d '{
    "exchange": "orders",
    "routing_key": "order.created",
    "payload": { "id": "evt-1", "data": {} }
  }'`,
				RespExample: `{ "status": "published", "exchange": "orders",
  "routing_key": "order.created", "bytes": 42 }`,
			},
			{
				Method:      "GET",
				Path:        "/api/publisher/health",
				Anchor:      "publisher-health",
				Desc:        "Answers ok when the publisher module is on; it does not check the broker.",
				RespType:    "{status}",
				ReqExample:  `curl http://localhost:8081/api/publisher/health`,
				RespExample: `{ "status": "ok" }`,
			},
		},
	}
}
