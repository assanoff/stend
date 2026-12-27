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
					{Name: "consumer", Type: "string", Desc: "name; empty → all"},
					{Name: "limit", Type: "int", Desc: "default 100, max 1000"},
				},
				RespType:   "ConsumerMessages",
				ReqExample: `curl http://localhost:8081/api/consumer/messages?consumer=ex:q`,
				RespExample: `{ "consumer":"ex:q", "count":1,
  "messages":[{ "routing_key":"user.created", "body":"…", "timestamp":"…" }] }`,
			},
			{
				Method:      "GET",
				Path:        "/api/consumer/status",
				Anchor:      "consumer-status",
				Desc:        "Consumer status (connection, number of captured messages).",
				RespType:    "ConsumerStatus",
				ReqExample:  `curl http://localhost:8081/api/consumer/status`,
				RespExample: `{ "consumers": [ { "name":"ex:q", "connected":true, "count":1 } ] }`,
			},
			{
				Method:      "POST",
				Path:        "/api/consumer/clear",
				Anchor:      "consumer-clear",
				Desc:        "Drop collected messages.",
				RespType:    "{status}",
				ReqExample:  `curl -X POST http://localhost:8081/api/consumer/clear`,
				RespExample: `{ "status": "ok" }`,
			},
		},
	}
}
