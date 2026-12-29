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
				Desc:        "Connect a user to Centrifugo and subscribe to a channel; the answer comes when the subscription is on. The tokens are made from user_id.",
				ParamsLabel: "Body — JSON",
				ParamsHead:  "Field",
				Params: []apidocs.Param{
					{Name: "user_id", Type: "int", Desc: "the user, a positive number; one connection a user", Required: true},
					{Name: "channel", Type: "string", Desc: "channel to subscribe to; default user#<user_id>"},
				},
				RespType:    "{status, user_id, channel}",
				ReqExample:  `curl -X POST http://localhost:8081/api/websocket/connect -d '{"user_id":100,"channel":"user#100"}'`,
				RespExample: `{ "status": "connected", "user_id": 100, "channel": "user#100" }`,
			},
			{
				Method:      "GET",
				Path:        "/api/websocket/messages",
				Anchor:      "websocket-messages",
				Desc:        "Messages a connected user got, the last 1000 (for [Asserts] in hurl).",
				ParamsLabel: "Parameters",
				ParamsHead:  "Name",
				Params: []apidocs.Param{
					{Name: "user_id", Type: "int", Desc: "a connected user", Required: true},
				},
				RespType:   "WSMessages",
				ReqExample: `curl 'http://localhost:8081/api/websocket/messages?user_id=100'`,
				RespExample: `{ "user_id":100, "channel":"user#100", "count":1,
  "messages":[{ "channel":"user#100", "data":"…", "timestamp":"…" }] }`,
			},
			{
				Method:      "GET",
				Path:        "/api/websocket/status",
				Anchor:      "websocket-status",
				Desc:        "The connected users, their channels and how many messages each got.",
				RespType:    "WSStatus",
				ReqExample:  `curl http://localhost:8081/api/websocket/status`,
				RespExample: `{ "count":1, "connections":[{ "user_id":100, "channel":"user#100", "message_count":1 }] }`,
			},
			{
				Method:      "DELETE",
				Path:        "/api/websocket/disconnect",
				Anchor:      "websocket-disconnect",
				Desc:        "Close the connection of a user and drop its messages.",
				ParamsLabel: "Parameters",
				ParamsHead:  "Name",
				Params: []apidocs.Param{
					{Name: "user_id", Type: "int", Desc: "a connected user", Required: true},
				},
				RespType:    "{status, user_id}",
				ReqExample:  `curl -X DELETE 'http://localhost:8081/api/websocket/disconnect?user_id=100'`,
				RespExample: `{ "status": "disconnected", "user_id": 100 }`,
			},
		},
	}
}
