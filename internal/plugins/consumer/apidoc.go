package consumer

import "github.com/assanoff/stend/internal/ui/apidocs"

var _ apidocs.Documented = (*Plugin)(nil)

// APIDoc returns the consumer docs metadata for the /api/docs page.
func (p *Plugin) APIDoc() apidocs.Group {
	return apidocs.Group{
		Module: "consumer",
		Title:  "Consumer — RabbitMQ",
		Routes: []apidocs.Route{
			{
				Method:      "GET",
				Path:        "/api/consumer/messages",
				Anchor:      "consumer-messages",
				Desc:        "Messages captured from RabbitMQ queues.",
				ParamsLabel: "Parameters",
				ParamsHead:  "Name",
				Params: []apidocs.Param{
					{Name: "consumer", Type: "string", Desc: "name; empty → all, as an object keyed by the name"},
					{Name: "limit", Type: "int", Desc: "default 100, max 1000"},
				},
				RespType:   "ConsumerMessages",
				ReqExample: `curl 'http://localhost:8081/api/consumer/messages?consumer=orders'`,
				RespExample: `{ "consumer":"orders", "count":1,
  "messages":[{ "exchange":"orders", "queue":"stend.orders", "routing_key":"order.created",
    "headers":{}, "body":"…", "timestamp":"…" }] }`,
			},
			{
				Method:      "GET",
				Path:        "/api/consumer/status",
				Anchor:      "consumer-status",
				Desc:        "The consumers by name: what each is bound to and how many messages it has.",
				RespType:    "ConsumerStatus",
				ReqExample:  `curl http://localhost:8081/api/consumer/status`,
				RespExample: `{ "orders": { "exchange":"orders", "queue":"stend.orders", "routing_key":"order.#", "message_count":1 } }`,
			},
			{
				Method:      "POST",
				Path:        "/api/consumer/clear",
				Anchor:      "consumer-clear",
				Desc:        "Drop the messages of one consumer, or of all.",
				ParamsLabel: "Parameters",
				ParamsHead:  "Name",
				Params: []apidocs.Param{
					{Name: "consumer", Type: "string", Desc: "name; empty → all, and the status is \"all cleared\""},
				},
				RespType:    "{status, consumer}",
				ReqExample:  `curl -X POST 'http://localhost:8081/api/consumer/clear?consumer=orders'`,
				RespExample: `{ "status": "cleared", "consumer": "orders" }`,
			},
		},
	}
}
