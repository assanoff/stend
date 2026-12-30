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
	sessionParam := apidocs.Param{Name: "session", Type: "string",
		Desc: "session id; empty → current"}
	return apidocs.Group{
		Module: "mockserver",
		Title:  "MockServer — HTTP and gRPC mocks",
		Routes: []apidocs.Route{
			{
				Method:      "GET",
				Path:        "/api/mockserver/api/mocks",
				Anchor:      "mock-list",
				Desc:        "List the mocks of a session.",
				ParamsLabel: "Parameters",
				ParamsHead:  "Name",
				Params: []apidocs.Param{
					sessionParam,
					{Name: "id", Type: "string", Desc: "only the mock with this state.id"},
				},
				RespType:   "[]Mock",
				ReqExample: `curl http://localhost:8081/api/mockserver/api/mocks`,
				RespExample: `[{ "request": { "method": { "matcher":"ShouldEqual", "value":"GET" },
                "path": { "matcher":"ShouldEqual", "value":"/x" } },
   "response": { "status":200, "body":"ok" },
   "state": { "id":"…", "times_count":0 } }]`,
			},
			{
				Method:      "POST",
				Path:        "/api/mockserver/api/mocks",
				Anchor:      "mock-add",
				Desc:        "Add mocks: a list, or one mock as a JSON object. A mock is a request match + response (or dynamic_response/proxy). A gRPC call is POST /package.Service/Method with its message as JSON; the header grpc-status of the response is its status. ?reset=true resets first, ?session=<name> starts a new session first.",
				ParamsLabel: "Body — Mock or []Mock",
				ParamsHead:  "Field",
				Params: []apidocs.Param{
					{Name: "request", Type: "MockRequest", Desc: "method / path / headers / body to match", Required: true},
					{Name: "response", Type: "MockResponse", Desc: "status/headers/body (or dynamic_response/proxy)"},
					{Name: "context", Type: "MockContext", Desc: "times (how often it fires) and so on"},
				},
				RespType:   "[]Mock",
				RespDesc:   "All mocks of the current session, each with its id in state.id.",
				ReqExample: `curl -X POST http://localhost:8081/api/mockserver/api/mocks -H 'Content-Type: application/json' -d '[{"request":{"method":"GET","path":"/x"},"response":{"status":200,"body":"ok"}}]'`,
				RespExample: `[{ "request": { "method": { "matcher":"ShouldEqual", "value":"GET" },
                "path": { "matcher":"ShouldEqual", "value":"/x" } },
   "response": { "status":200, "body":"ok" },
   "state": { "id":"…", "times_count":0 } }]`,
			},
			{
				Method:      "PUT",
				Path:        "/api/mockserver/api/mocks/{id}",
				Anchor:      "mock-update",
				Desc:        "Replace a mock by id. It keeps its context, the times it answers, when the body has none.",
				ParamsLabel: "Body — Mock",
				ParamsHead:  "Field",
				Params: []apidocs.Param{
					{Name: "request", Type: "MockRequest", Desc: "as in POST /mocks", Required: true},
					{Name: "response", Type: "MockResponse", Desc: "as in POST /mocks"},
				},
				RespType:   "Mock",
				ReqExample: `curl -X PUT http://localhost:8081/api/mockserver/api/mocks/<id> -H 'Content-Type: application/json' -d '{"request":{"method":"GET","path":"/x"},"response":{"status":404}}'`,
				RespExample: `{ "request": { "method": { "matcher":"ShouldEqual", "value":"GET" },
               "path": { "matcher":"ShouldEqual", "value":"/x" } },
  "response": { "status":404 }, "state": { "id":"…" } }`,
			},
			{
				Method:      "DELETE",
				Path:        "/api/mockserver/api/mocks/{id}",
				Anchor:      "mock-delete",
				Desc:        "Delete a mock by id.",
				ParamsLabel: "Parameters",
				ParamsHead:  "Name",
				Params:      []apidocs.Param{sessionParam},
				RespType:    "204, no body",
				ReqExample:  `curl -X DELETE http://localhost:8081/api/mockserver/api/mocks/<id>`,
			},
			{
				Method:     "POST",
				Path:       "/api/mockserver/api/mocks/lock",
				Anchor:     "mock-lock",
				Desc:       "Lock mocks: a reset keeps them, and every new session gets a copy. The body is a list of ids. /mocks/unlock is the opposite.",
				RespType:   "[]Mock",
				RespDesc:   "The mocks it changed.",
				ReqExample: `curl -X POST http://localhost:8081/api/mockserver/api/mocks/lock -H 'Content-Type: application/json' -d '["<id>"]'`,
				RespExample: `[{ "request": { "path": { "matcher":"ShouldEqual", "value":"/x" } },
   "state": { "id":"…", "locked":true } }]`,
			},
			{
				Method:      "GET",
				Path:        "/api/mockserver/api/history",
				Anchor:      "mock-history",
				Desc:        "History of requests that reached the mock engine (for [Asserts] in hurl).",
				ParamsLabel: "Parameters",
				ParamsHead:  "Name",
				Params: []apidocs.Param{
					sessionParam,
					{Name: "path", Type: "string", Desc: "regular expression on the path; empty → all"},
					{Name: "method", Type: "string", Desc: "method, in any case"},
					{Name: "status", Type: "int", Desc: "status of the answer"},
					{Name: "only_failed", Type: "bool", Desc: "true → only answers with status 400 and above"},
					{Name: "limit", Type: "int", Desc: "the first N entries; default 200, max 1000"},
				},
				RespType:   "[]Entry",
				ReqExample: `curl 'http://localhost:8081/api/mockserver/api/history?path=^/x$'`,
				RespExample: `[{ "context": { "mock_id":"…", "mock_type":"static" },
   "request": { "method":"GET", "path":"/x", "date":"…" }, "response": { "status":200, "date":"…" } }]`,
			},
			{
				Method:      "GET",
				Path:        "/api/mockserver/api/sessions",
				Anchor:      "mock-sessions",
				Desc:        "List sessions. A session is an isolated set of mocks plus history; the engine answers by the current one.",
				RespType:    "[]Session",
				ReqExample:  `curl http://localhost:8081/api/mockserver/api/sessions`,
				RespExample: `[{ "id":"…", "name":"…", "date":"…", "mocks":[], "history":[] }]`,
			},
			{
				Method:      "POST",
				Path:        "/api/mockserver/api/sessions",
				Anchor:      "mock-session-new",
				Desc:        "Start a new session and make it the current one. It has the locked mocks and no history.",
				ParamsLabel: "Parameters",
				ParamsHead:  "Name",
				Params:      []apidocs.Param{{Name: "name", Type: "string", Desc: "session name (optional)"}},
				RespType:    "Session",
				ReqExample:  `curl -X POST 'http://localhost:8081/api/mockserver/api/sessions?name=run-1'`,
				RespExample: `{ "id":"…", "name":"run-1", "date":"…" }`,
			},
			{
				Method:      "POST",
				Path:        "/api/mockserver/api/sessions/verify",
				Anchor:      "mock-session-verify",
				Desc:        "Verify that every mock with context.times was called that many times, and that no request went without a mock.",
				ParamsLabel: "Parameters",
				ParamsHead:  "Name",
				Params:      []apidocs.Param{sessionParam},
				RespType:    "VerifyResult",
				ReqExample:  `curl -X POST http://localhost:8081/api/mockserver/api/sessions/verify`,
				RespExample: `{ "session_id":"…",
  "mocks": { "verified":true, "all_used":true, "message":"…" },
  "history": { "verified":true, "message":"History is clean" } }`,
			},
			{
				Method:      "POST",
				Path:        "/api/mockserver/api/reset",
				Anchor:      "mock-reset",
				Desc:        "Remove all sessions with their history and start a new one, which keeps the locked mocks.",
				ParamsLabel: "Parameters",
				ParamsHead:  "Name",
				Params: []apidocs.Param{
					{Name: "force", Type: "bool", Desc: "true → drop the locked mocks too"},
				},
				RespType:    "{message}",
				ReqExample:  `curl -X POST http://localhost:8081/api/mockserver/api/reset`,
				RespExample: `{ "message": "Reset successful" }`,
			},
		},
	}
}
