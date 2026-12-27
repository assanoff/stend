package websocket

import "github.com/assanoff/stend/internal/ui/apidocs"

var _ apidocs.Documented = (*Plugin)(nil)

// APIDoc returns the websocket module docs metadata for the /api/docs page.
func (p *Plugin) APIDoc() apidocs.Group {
	return apidocs.Group{
		Module: "websocket",
		Title:  "WebSocket — Centrifugo",
		Routes: []apidocs.Route{
			{
				Method:      "POST",
				Path:        "/api/websocket/connect",
				Anchor:      "websocket-connect",
				Desc:        "Connect to Centrifugo and subscribe to a channel (the token is generated from user_id).",
				ParamsLabel: "Body — JSON",
				ParamsHead:  "Field",
				Params: []apidocs.Param{
					{Name: "user_id", Type: "int", Desc: "user (for the JWT token)", Required: true},
					{Name: "channel", Type: "string", Desc: "channel to subscribe to", Required: true},
				},
				RespType:    "{status}",
				ReqExample:  `curl -X POST http://localhost:8081/api/websocket/connect -d '{"user_id":100,"channel":"user#100"}'`,
				RespExample: `{ "status": "connected", "channel": "user#100" }`,
			},
			{
				Method:      "GET",
				Path:        "/api/websocket/messages",
				Anchor:      "websocket-messages",
				Desc:        "Messages received over subscriptions (for [Asserts] in hurl).",
				ParamsLabel: "Parameters",
				ParamsHead:  "Name",
				Params: []apidocs.Param{
					{Name: "channel", Type: "string", Desc: "filter by channel; empty → all"},
				},
				RespType:    "WSMessages",
				ReqExample:  `curl http://localhost:8081/api/websocket/messages?channel=user%23100`,
				RespExample: `{ "count":1, "messages":[{ "channel":"user#100", "data":"…", "timestamp":"…" }] }`,
			},
			{
				Method:      "GET",
				Path:        "/api/websocket/status",
				Anchor:      "websocket-status",
				Desc:        "Status of active connections and subscriptions.",
				RespType:    "WSStatus",
				ReqExample:  `curl http://localhost:8081/api/websocket/status`,
				RespExample: `{ "connections":[{ "channel":"user#100", "connected":true, "count":1 }] }`,
			},
			{
				Method:      "DELETE",
				Path:        "/api/websocket/disconnect",
				Anchor:      "websocket-disconnect",
				Desc:        "Close connections and subscriptions, drop collected messages.",
				RespType:    "{status}",
				ReqExample:  `curl -X DELETE http://localhost:8081/api/websocket/disconnect`,
				RespExample: `{ "status": "disconnected" }`,
			},
		},
	}
}
