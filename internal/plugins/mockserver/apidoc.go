package mockserver

import "github.com/assanoff/stend/internal/ui/apidocs"

var _ apidocs.Documented = (*Plugin)(nil)

// APIDoc returns the mockserver docs metadata for the /api/docs page. It covers
// a curated subset, the JSON namespace /api/mockserver/api/* (for programmatic
// clients); UI pages and htmx fragments are not documented. The mock engine
// listens on a separate port (:8080 in the container) and matches incoming
// requests against the mocks of the current session; a route takes the session
// of its answer from the query parameter "session", by default the current one.
func (p *Plugin) APIDoc() apidocs.Group {
	return apidocs.Group{
		Module: "mockserver",
		Title:  "MockServer — HTTP and gRPC mocks",
		Routes: []apidocs.Route{
			{
				Method:      "GET",
				Path:        "/api/mockserver/api/mocks",
				Anchor:      "mock-list",
				Desc:        "List the session mocks (X-Session; empty → current).",
				RespType:    "[]Mock",
				ReqExample:  `curl http://localhost:8081/api/mockserver/api/mocks`,
				RespExample: `[{ "request": { "method":"GET", "path":"/x" }, "response": { "status":200, "body":"…" } }]`,
			},
			{
				Method:      "POST",
				Path:        "/api/mockserver/api/mocks",
				Anchor:      "mock-add",
				Desc:        "Add mocks: a list, or one mock as a JSON object. A mock is a request match + response (or dynamic_response/proxy). A gRPC call is POST /package.Service/Method with its message as JSON; the header grpc-status of the response is its status.",
				ParamsLabel: "Body — Mock or []Mock",
				ParamsHead:  "Field",
				Params: []apidocs.Param{
					{Name: "request", Type: "MockRequest", Desc: "method / path / headers / body to match", Required: true},
					{Name: "response", Type: "MockResponse", Desc: "status/headers/body (or dynamic_response/proxy)"},
					{Name: "context", Type: "MockContext", Desc: "times (how often it fires) and so on"},
				},
				RespType:    "{status, added}",
				ReqExample:  `curl -X POST http://localhost:8081/api/mockserver/api/mocks -H 'Content-Type: application/json' -d '[{"request":{"method":"GET","path":"/x"},"response":{"status":200,"body":"ok"}}]'`,
				RespExample: `{ "status": "ok", "added": 1 }`,
			},
			{
				Method:      "PUT",
				Path:        "/api/mockserver/api/mocks/{id}",
				Anchor:      "mock-update",
				Desc:        "Update a mock by id.",
				RespType:    "Mock",
				ReqExample:  `curl -X PUT http://localhost:8081/api/mockserver/api/mocks/<id> -d '{…}'`,
				RespExample: `{ "request": {…}, "response": {…} }`,
			},
			{
				Method:      "DELETE",
				Path:        "/api/mockserver/api/mocks/{id}",
				Anchor:      "mock-delete",
				Desc:        "Delete a mock by id.",
				RespType:    "{status}",
				ReqExample:  `curl -X DELETE http://localhost:8081/api/mockserver/api/mocks/<id>`,
				RespExample: `{ "status": "ok" }`,
			},
			{
				Method:      "POST",
				Path:        "/api/mockserver/api/mocks/lock",
				Anchor:      "mock-lock",
				Desc:        "Lock mock(s) across sessions (a session reset does not drop them).",
				RespType:    "{status}",
				ReqExample:  `curl -X POST http://localhost:8081/api/mockserver/api/mocks/lock -d '{"ids":["<id>"]}'`,
				RespExample: `{ "status": "ok" }`,
			},
			{
				Method:      "GET",
				Path:        "/api/mockserver/api/history",
				Anchor:      "mock-history",
				Desc:        "History of requests that reached the mock engine (for [Asserts] in hurl).",
				ParamsLabel: "Parameters",
				ParamsHead:  "Name",
				Params: []apidocs.Param{
					{Name: "path", Type: "string", Desc: "filter by path; empty → all"},
				},
				RespType:    "[]Entry",
				ReqExample:  `curl http://localhost:8081/api/mockserver/api/history?path=/x`,
				RespExample: `[{ "request": { "method":"GET", "path":"/x", "headers":{…} }, "matched":"<mockId>" }]`,
			},
			{
				Method:      "GET",
				Path:        "/api/mockserver/api/sessions",
				Anchor:      "mock-sessions",
				Desc:        "List sessions. A session is an isolated set of mocks plus history (see the X-Session header).",
				RespType:    "[]Session",
				ReqExample:  `curl http://localhost:8081/api/mockserver/api/sessions`,
				RespExample: `[{ "id":"…", "name":"…", "date":"…", "mocks":[…] }]`,
			},
			{
				Method:      "POST",
				Path:        "/api/mockserver/api/sessions",
				Anchor:      "mock-session-new",
				Desc:        "Create a new (empty) session — a fresh isolated set of mocks and history.",
				ParamsLabel: "Body — JSON",
				ParamsHead:  "Field",
				Params:      []apidocs.Param{{Name: "name", Type: "string", Desc: "session name (optional)"}},
				RespType:    "Session",
				ReqExample:  `curl -X POST http://localhost:8081/api/mockserver/api/sessions -d '{"name":"run-1"}'`,
				RespExample: `{ "id":"…", "name":"run-1", "mocks":[] }`,
			},
			{
				Method:      "POST",
				Path:        "/api/mockserver/api/sessions/verify",
				Anchor:      "mock-session-verify",
				Desc:        "Verify that the expected session mocks were called the expected number of times.",
				RespType:    "VerifyResult",
				ReqExample:  `curl -X POST http://localhost:8081/api/mockserver/api/sessions/verify`,
				RespExample: `{ "ok": true, "unmatched": [] }`,
			},
			{
				Method:      "POST",
				Path:        "/api/mockserver/reset",
				Anchor:      "mock-reset",
				Desc:        "Reset mocks and history of the current session (locked mocks are kept).",
				RespType:    "{status}",
				ReqExample:  `curl -X POST http://localhost:8081/api/mockserver/reset`,
				RespExample: `{ "status": "ok" }`,
			},
		},
	}
}
