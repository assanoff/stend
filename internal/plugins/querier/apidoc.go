package querier

import "github.com/assanoff/stend/internal/ui/apidocs"

// APIDoc returns the doc metadata of the querier routes for the /api/docs page
// (implements apidocs.Documented). The core collects Groups from the module registry.
func (p *Plugin) APIDoc() apidocs.Group {
	return apidocs.Group{
		Module: "querier",
		Title:  "Querier — SQL over HTTP",
		Routes: []apidocs.Route{
			{
				Method:      "QUERY",
				Path:        "/api/querier",
				Anchor:      "querier-read",
				Desc:        "Read: operation=select (structured query) or read-only raw. QUERY is safe and idempotent, the body is JSON. Plain text is also accepted: a body that does not start with '{' is treated as raw SQL.",
				ParamsLabel: "Body — QuerierRequest (select)",
				ParamsHead:  "Field",
				Params: []apidocs.Param{
					{Name: "operation", Type: "string", Desc: "select | raw", Required: true},
					{Name: "table", Type: "string", Desc: "table name (validated)", Required: true},
					{Name: "columns", Type: "string[]", Desc: "columns; empty → all"},
					{Name: "where", Type: "Predicate[]", Desc: "{column,op,value}; op: eq/neq/lt/lte/gt/gte/isnull/isnotnull/in/notin/like/ilike/between"},
					{Name: "match", Type: "string", Desc: "all (AND, default) | any (OR)"},
					{Name: "order_by", Type: "Order[]", Desc: "{column,dir:asc|desc,nulls:first|last}"},
					{Name: "limit", Type: "int", Desc: "default 100, max 2000"},
					{Name: "offset", Type: "int", Desc: "default 0"},
				},
				RespType: "[]Row",
				RespDesc: "array of objects (keys = columns; NULL → null)",
				ReqExample: `curl -X QUERY http://localhost:8081/api/querier \
  -H 'Content-Type: application/json' \
  -d '{
    "operation": "select",
    "table": "orders",
    "columns": ["id","status","amount"],
    "where": [
      {"column":"status","op":"eq","value":"active"},
      {"column":"amount","op":"gte","value":100}
    ],
    "order_by": [{"column":"id","dir":"desc"}],
    "limit": 50
  }'`,
				RespExample: `[
  { "id": 42, "status": "active", "amount": 250 },
  { "id": 41, "status": "active", "amount": 100 }
]`,
			},
			{
				Method:      "POST",
				Path:        "/api/querier",
				Anchor:      "querier-write",
				Desc:        "Mutations: insert / update / truncate / write-raw. Same model; QUERY is rejected for them (not safe).",
				ParamsLabel: "Body — QuerierRequest (raw + base64)",
				ParamsHead:  "Field",
				Params: []apidocs.Param{
					{Name: "operation", Type: "string", Desc: "insert | update | truncate | raw", Required: true},
					{Name: "sql", Type: "string", Desc: "for raw; plain or base64"},
					{Name: "encoding", Type: "string", Desc: "plain (default) | base64"},
					{Name: "args", Type: "any[]", Desc: "positional $1..$n"},
					{Name: "rows", Type: "object[]", Desc: "for insert (identical keys)"},
					{Name: "set", Type: "object", Desc: "for update"},
					{Name: "tables", Type: "string[]", Desc: "for truncate"},
					{Name: "restart_identity", Type: "bool", Desc: "for truncate: RESTART IDENTITY (resets SERIAL/BIGSERIAL)"},
					{Name: "on_conflict", Type: "string", Desc: "do_nothing"},
				},
				RespType: "ExecResult",
				RespDesc: "{status, rows_affected} · truncate → {status, truncated[], restart_identity}",
				ReqExample: `curl -X POST http://localhost:8081/api/querier \
  -H 'Content-Type: application/json' \
  -d '{"operation":"truncate","tables":["orders","order_items"],"restart_identity":true}'`,
				RespExample: `{ "status": "ok", "truncated": ["orders","order_items"], "restart_identity": true }`,
			},
		},
	}
}
