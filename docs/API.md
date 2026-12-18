# stend HTTP API

Reference for every HTTP endpoint of `stend serve`. A running server also renders a browsable
reference at `GET /api/docs`, built from the enabled modules.

stend has no authentication, executes arbitrary SQL and can exec into containers. Run it only on
a local machine or in CI, never on an untrusted network.

## 1. Ports and conventions

| Port | Listener | Serves |
|---|---|---|
| `8081` (`STEND_PORT`) | API server | `/api/*`, the UI and embedded assets under `/assets/` |
| `8080` (fixed) | mock engine | every request, matched against the mocks of the current session (section 5.5) |

- Module routes are mounted under `/api/<module>` on the API port. A disabled module has no
  routes (404). See the README for when each module is enabled.
- Requests and responses are JSON unless stated otherwise. Errors are `{"error": "..."}`; the
  mock server uses `{"message": "..."}`.
- Every API request is access-logged; a panicking handler returns 500. No CORS headers are set.
- `QUERY` is the HTTP method for safe reads that carry a body. curl sends it with `-X QUERY`;
  Hurl accepts it as a method name.

## 2. Core

### `GET /`

Redirects (302) to the first UI page, `/api/mockserver/history`.

### `GET /api/plugins`

Enabled modules.

```json
{
  "plugins": [
    {"name": "querier", "display_name": "SQL Querier", "description": "...", "icon": "...",
     "enabled": true, "has_ui": true, "ui_path": "/api/querier", "healthy": true}
  ],
  "count": 1
}
```

### `GET /api/health`

Health of all enabled modules: **200** when all are healthy, **503** otherwise. The querier pings
the database; the other modules report whether they initialised.

```json
{"status": true, "plugins": [...], "unhealthy_plugins": []}
```

### `GET /api/info`

```json
{"name": "stend", "version": "v0.1.0", "plugins_count": 5}
```

`name` and `version` are fixed strings; use `stend version` for the build version.

### `GET /api/sleep?pause=<seconds>`

Blocks for `pause` whole seconds, for waits in tests.

- **200** `{"slept_seconds": 2, "status": "ok"}`
- **400** `{"error": "invalid pause parameter, expected positive integer"}` when `pause` is
  missing, not an integer or negative.

### `GET /api/docs`

HTML API reference.

### `GET /assets/<file>`

Embedded static files for the UI (`Cache-Control: no-cache`).

## 3. Querier: `/api/querier`

SQL against the PostgreSQL database configured in `postgres.env`. One path; the method states
whether the operation reads or writes, the `operation` field picks the branch:

| Method | Operations | Response |
|---|---|---|
| `QUERY` | `select`, `raw` | array of row objects |
| `POST` | `insert`, `update`, `truncate`, `raw` | `{status, rows_affected}`, or the truncate result |

A write operation sent with `QUERY`, or `select` sent with `POST`, is rejected with **400**.

Body formats, detected by the first non-whitespace character:

- `{` - the JSON model below.
- anything else - the whole body is raw SQL (`operation: raw`). `QUERY` returns rows, `POST`
  returns `rows_affected`. This is the shortest form for hand-written tests.

### JSON model

```json
{
  "operation": "select | insert | update | truncate | raw",

  "table": "orders",
  "columns": ["id", "status"],
  "where": [
    {"column": "status", "op": "eq", "value": "paid"},
    {"column": "id", "op": "in", "value": [1, 2, 3]},
    {"column": "deleted_at", "op": "isnull"}
  ],
  "match": "all",
  "order_by": [{"column": "created_at", "dir": "desc", "nulls": "last"}],
  "limit": 100,
  "offset": 0,

  "rows": [{"id": 1, "status": "new"}],
  "on_conflict": "do_nothing",

  "set": {"status": "paid"},

  "tables": ["orders", "order_items"],
  "restart_identity": true,

  "sql": "SELECT ...",
  "encoding": "plain",
  "args": [42]
}
```

| Field | Used by | Meaning |
|---|---|---|
| `table` | select, insert, update, truncate | table name |
| `columns` | select | columns to return; empty means `*` |
| `where` | select, update | predicates `{column, op, value}` |
| `match` | select, update | `all` (AND, default) or `any` (OR) |
| `order_by` | select | `{column, dir: asc\|desc, nulls: first\|last}` |
| `limit`, `offset` | select | `limit` default 100, maximum 2000; `offset` default 0 |
| `rows` | insert | rows to insert; every row must have the keys of the first row |
| `on_conflict` | insert | empty or `do_nothing` (`ON CONFLICT DO NOTHING`) |
| `set` | update | columns to set |
| `tables` | truncate | tables to truncate (or a single `table`) |
| `restart_identity` | truncate | add `RESTART IDENTITY` (resets sequences) |
| `sql` | raw | SQL text with positional `$1..$n` placeholders |
| `encoding` | raw | `plain` (default) or `base64` (`sql` is base64-encoded) |
| `args` | raw | values for the placeholders |

`where` operators: `eq`, `neq`, `lt`, `lte`, `gt`, `gte`, `like`, `ilike`, `isnull`,
`isnotnull` (no `value`), `in` and `notin` (non-empty array), `between` (`[lo, hi]`). An empty
`op` means `eq`. For nested conditions use `raw`. An `update` without `where` updates every row.

Safety: table and column names must match `^[a-zA-Z_][a-zA-Z0-9_]*$` and are quoted; values
are always bound as parameters. Array and object values in `rows` and `set` are bound as JSON
strings, which suits `json`/`jsonb` columns. `raw` SQL is executed as is.

Timeouts: 5 s for reads, 15 s for writes.

### Responses

- Reads: an array of objects keyed by column name; SQL `NULL` is `null`. An empty result is
  `[]`.
- `insert`, `update`, write `raw`: `{"status": "ok", "rows_affected": 3}`.
- `truncate`: `TRUNCATE TABLE ... [RESTART IDENTITY] CASCADE` in one statement:
  `{"status": "ok", "truncated": ["orders", "order_items"], "restart_identity": true}`.
  `TRUNCATE` locks every table it empties, so it can deadlock with the service under test; when
  Postgres aborts it as the deadlock victim, stend runs it again a few times before it fails.
- Errors: **400** for an invalid request, **500** for a database error, both as `{"error": "..."}`.

### Examples

````hurl
QUERY http://{{stend_host}}/api/querier
```
SELECT id, status FROM orders WHERE customer_id = 42 ORDER BY id
```
HTTP 200
[Asserts]
jsonpath "$" count == 2
````

```sh
# structured read
curl -X QUERY http://localhost:8081/api/querier -H 'Content-Type: application/json' -d '{
  "operation": "select", "table": "orders", "columns": ["id", "status"],
  "where": [{"column": "status", "op": "eq", "value": "paid"}],
  "order_by": [{"column": "id", "dir": "desc"}], "limit": 50}'

# seed
curl -X POST http://localhost:8081/api/querier -H 'Content-Type: application/json' -d '{
  "operation": "insert", "table": "orders", "on_conflict": "do_nothing",
  "rows": [{"id": 1, "status": "new", "metadata": {"source": "e2e"}}]}'

# move a timestamp into the past
curl -X POST http://localhost:8081/api/querier -H 'Content-Type: application/json' -d '{
  "operation": "raw",
  "sql": "UPDATE orders SET created_at = NOW() - INTERVAL '\''7 days'\'' WHERE id = $1",
  "args": [42]}'

# reset
curl -X POST http://localhost:8081/api/querier -H 'Content-Type: application/json' \
  -d '{"operation": "truncate", "tables": ["orders", "order_items"], "restart_identity": true}'
```

### UI routes

| Route | Returns |
|---|---|
| `GET /api/querier` | query builder page (HTML) |
| `POST /api/querier/ui/run` | result table fragment |
| `POST /api/querier/ui/preview` | generated SQL fragment |

## 4. Publisher: `/api/publisher`

### `POST /api/publisher/publish`

Publishes `payload` byte for byte (no envelope) with content type `application/json`, and
answers after the broker confirms the message (timeout 5 s).

```json
{"exchange": "orders", "routing_key": "order.created", "payload": {"id": 42, "status": "new"}}
```

- `exchange`, `routing_key` and `payload` are required. Accepted aliases: `EXCHANGE`,
  `ROUTING_KEY` or `routingKey`, `PAYLOAD`.
- The publisher does not declare exchanges. `amq.default` is the default exchange: the message
  goes to the queue named by `routing_key`.
- **200** `{"status": "published", "exchange": "orders", "routing_key": "order.created", "bytes": 27}`
- **400** invalid JSON, a missing field or an empty payload; **500** the broker did not accept
  the message.

### `GET /api/publisher/health`

**200** `{"status": "ok"}` (the module is enabled).

## 5. Mock server

The mock server has two parts: an admin API on the API port and the mock engine on port `8080`.

### 5.1 Concepts

- A **session** is a set of mocks plus the history of requests the engine received. The engine
  always uses the **current** (most recently created) session. Admin endpoints accept an optional
  `session=<id>` query parameter; empty means the current session.
- Sessions are persisted to `STEND_MOCKS_DIR` (default `sessions/`) and reloaded on start.
- A **locked** mock survives a reset and is copied into every new session.
- **Two namespaces** expose the same handlers:
  - `/api/mockserver/api/*` - for tests and scripts. Mocks added here live in memory only.
  - `/api/mockserver/*` - used by the UI. After a successful mock change the current session's
    mocks are written back to the `STEND_INITIAL_MOCKS` file (when it is set).
- Request bodies: JSON with `Content-Type: application/json`, YAML with `application/x-yaml` or
  no `Content-Type`.
- Responses are JSON; send `Accept: application/x-yaml` to get YAML. Errors are
  `{"message": "..."}`.

### 5.2 Admin endpoints

Paths are relative to `/api/mockserver/api`. Unless noted, the same path also exists under
`/api/mockserver`.

| Method and path | Query | Body | Response |
|---|---|---|---|
| `GET /mocks` (only under `/api`) | `session`, `id` | - | mocks of the session (or the one with `id`) |
| `POST /mocks` | `reset=true`, `session=<name>` | Mock or list of Mocks | all mocks of the current session |
| `PUT /mocks/{id}` | `session` | Mock | the updated mock; **404** unknown id |
| `DELETE /mocks/{id}` | `session` | - | **204** |
| `POST /mocks/lock` | - | list of mock ids | the affected mocks |
| `POST /mocks/unlock` | - | list of mock ids | the affected mocks |
| `GET /history` (only under `/api`) | `session`, `path`, `method`, `status`, `only_failed`, `limit` | - | history entries (5.6) |
| `GET /history/export` | same as `/history` | - | the same, as a file download |
| `GET /history/summary` | `session` | - | flow graph entries `{type, message, from, to, date}` |
| `GET /sessions` | - | - | all sessions with their mocks and history |
| `POST /sessions` | `name` | - | new session `{id, name, date}` |
| `PUT /sessions` | - | `{"id": "...", "name": "..."}` | renamed session `{id, name, date}` |
| `POST /sessions/verify` | `session` | - | verification result (5.7) |
| `GET /sessions/summary` | - | - | `[{id, name, date}]` |
| `POST /sessions/import` | - | JSON list of sessions | replaces all sessions; returns their summaries |
| `GET /sessions/export` | `session` | - | one session or all, as a file download |
| `POST /reset` | `force=true` | - | `{"message": "Reset successful"}` |

Details:

- `POST /mocks`: `reset=true` resets first (as `POST /reset`); `session=<name>` first starts a new
  session with that name. Each mock gets an id in `state.id`.
- `GET /history` filters: `path` is a regular expression on the request path, `method` an exact
  method, `status` an exact response status, `only_failed=true` keeps responses with status 400
  and above. `limit` keeps the first N matching entries in arrival order: 200 by default, values
  outside 1-1000 fall back to 200.
- `POST /reset` removes all sessions and their history and starts a new session that keeps the
  locked mocks; with `force=true` locked mocks are dropped too.

UI-only routes under `/api/mockserver` (HTML):

| Route | Purpose |
|---|---|
| `GET /api/mockserver`, `/history`, `/mocks`, `/visualize` | pages |
| `GET /api/mockserver/fragments/{history-list, history-detail, mocks-list, mock-editor, mocks-source, sessions-list, session-summary, session-verify, import-modal, visualization, initial-status}` | htmx fragments |
| `POST /api/mockserver/fragments/session-verify`, `POST /api/mockserver/fragments/import` | verify, import sessions |
| `POST /api/mockserver/mocks/source` | save raw YAML to the mocks file and reload the session |
| `POST /api/mockserver/mocks/reload` | reload the session's mocks from the mocks file |
| `POST /api/mockserver/fragments/mock`, `PUT /api/mockserver/fragments/mock/{id}` | mock editor: create / update a mock from the editor form (flat JSON); answers HTML, 4xx with an alert |
| `POST /api/mockserver/fragments/mock/{id}/lock`, `.../unlock` | lock / unlock a mock of the current session; answers its card |

Note: `GET /api/mockserver/mocks` and `GET /api/mockserver/history` are UI pages; JSON lives under
`/api/mockserver/api/`.

### 5.3 Mock format

A mock is a request matcher plus exactly one of `response`, `dynamic_response` or `proxy`.

```yaml
- request:
    method: POST                          # default: any method
    path: /v1/payments                    # default: any path
    query_params:
      currency: EUR
    headers:
      X-Request-Id:
        matcher: ShouldMatch
        value: "^[a-f0-9-]{36}$"
    body:                                 # JSON body: path -> matcher
      order_id: "42"
      amount: {matcher: ShouldMatch, value: "^[0-9]+$"}
  response:
    status: 201                           # default 200
    headers:
      Content-Type: application/json
    body: '{"payment_id": "pay-1"}'
    delay: 50ms                           # or {min: 10ms, max: 200ms}
  context:
    times: 1                              # fire at most once; 0 or absent = unlimited
  state:
    locked: true
```

The same mock in JSON:

```json
{
  "request": {"method": "POST", "path": "/v1/payments"},
  "response": {"status": 201, "headers": {"Content-Type": ["application/json"]},
               "body": "{\"payment_id\": \"pay-1\"}", "delay": 50000000},
  "context": {"times": 1}
}
```

In JSON, durations (`delay`, `delay.min`, `delay.max`) are integers in nanoseconds; YAML accepts Go
duration strings such as `250ms`. Header values may be a string or a list. The server adds
`state` (`id`, `times_count`, `locked`, `creation_date`).

### 5.4 Matching

- A matcher is either a plain string (`ShouldEqual`) or `{matcher, value}`.
- Matchers: `ShouldEqual`, `ShouldNotEqual`, `ShouldMatch`, `ShouldNotMatch` (Go regular
  expressions), `ShouldContainSubstring`, `ShouldNotContainSubstring`, `ShouldStartWith`,
  `ShouldNotStartWith`, `ShouldEndWith`, `ShouldNotEndWith`, `ShouldBeEmpty`,
  `ShouldNotBeEmpty`, `ShouldEqualJSON`, `ShouldResemble`, `ShouldNotResemble`,
  `ShouldAlmostEqual`, `ShouldNotAlmostEqual`.
- `headers` and `query_params` map a name to one matcher or a list. Every listed name must be
  present, and every matcher of a name must match at least one of its values. Header names are
  compared in canonical form (`X-Request-Id`, not `x-request-id`).
- `body` is either one matcher for the whole raw body, or a map from a dotted JSON path
  (`customer.id`) to a matcher on the value at that path. A form-encoded body
  (`application/x-www-form-urlencoded`) is converted to JSON first.
- `path` is matched against the escaped request path, without the query string.

### 5.5 Mock engine (port 8080)

Every request to port `8080`, any method and path, is matched against the mocks of the current
session. Newer mocks are checked first; the first match wins.

1. A matching mock whose `context.times` is reached is skipped.
2. The selected mock's `state.times_count` is incremented and its response is produced:
   `response` as written, `dynamic_response` rendered (5.8), or `proxy` forwarded (5.9).
3. The delay is applied: a fixed value, or a random value between `min` and `max`.

Status codes of the engine itself:

| Status | Meaning | Body |
|---|---|---|
| 666 | no mock matched | `{"message": "No mock found matching the request", "request": {...}}` |
| 666 | only exhausted mocks matched | `{"message": "Matching mock found but was exceeded", "request": {...}, "nearest": [...]}` |
| 601 | dynamic response failed | `{"message": "Error during template engine execution: ...", "request": {...}}` |
| 602 | proxy request failed | `{"message": "Error during request redirection: ...", "request": {...}}` |
| 600 | internal error | `{"message": "...", "request": {...}}` |

Every request is recorded in the session history, matched or not.

### 5.6 History entry

```json
{
  "context": {"mock_id": "Xy12abC", "mock_type": "static", "delay": "50ms"},
  "request": {
    "path": "/v1/payments", "method": "POST", "origin": "172.18.0.5",
    "body_string": "{\"order_id\": 42}", "body": {"order_id": 42},
    "query_params": {"currency": ["EUR"]}, "headers": {"Content-Type": ["application/json"]},
    "date": "2026-01-01T10:00:00Z"
  },
  "response": {"status": 201, "body": {"payment_id": "pay-1"}, "headers": {...}, "date": "..."}
}
```

- `mock_type` is `static`, `dynamic` or `proxy`; `context` is empty when no mock matched.
- `request.body` is the parsed JSON object when the body is one, otherwise the raw string.
  `response.body` is parsed JSON when possible.
- `origin` comes from `X-Forwarded-For`, then `X-Real-Ip`, then the client address.

Typical assertion in Hurl:

```hurl
GET http://{{stend_host}}/api/mockserver/api/history
[QueryStringParams]
path: ^/v1/payments$
method: POST
HTTP 200
[Asserts]
jsonpath "$" count == 1
jsonpath "$[0].request.body.order_id" == 42
```

### 5.7 Verification

`POST /api/mockserver/api/sessions/verify[?session=<id>]`:

```json
{
  "session_id": "...",
  "mocks": {"verified": true, "all_used": false, "message": "Some mocks don't match expectations",
            "unused": [...]},
  "history": {"verified": true, "message": "History is clean"}
}
```

- `mocks.verified`: every mock with `context.times > 0` was called exactly that many times
  (`failures` lists the others).
- `mocks.all_used`: every mock was called at least once (`unused` lists the others).
- `history.verified`: no entry has a status above 600 (`failures` lists them).

### 5.8 Dynamic responses

`dynamic_response: {engine, script}`. The script produces a whole response: `status`, `headers`,
`body`, optional `delay`.

| Engine | Script output |
|---|---|
| `go_template`, `go_template_yaml` | Go template rendering a YAML response |
| `go_template_json` | Go template rendering a JSON response; a non-string `body` is serialised to JSON |
| `lua` | Lua script that returns a table; a table `body` is serialised to JSON |

Go templates get `.Request` (fields as in the history entry: `.Path`, `.Method`, `.Origin`,
`.Body`, `.BodyString`, `.Date`; `.QueryParams.Get "name"` and `.Headers.Get "Name"`). Available
functions: [Sprig](https://masterminds.github.io/sprig/) plus fake-data helpers:

| Function | Result |
|---|---|
| `fakeNumber min max`, `fakeFloat min max` | random number in the range |
| `fakeDigits n` | string of `n` digits |
| `fakeFirstName`, `fakeLastName`, `fakeName`, `fakePhone`, `fakeEmail` | person data |
| `fakeCity`, `fakeCountry`, `fakeWord`, `fakeUUID`, `fakeBool` | misc values |
| `fakePick "a" "b" ...` | one of the arguments |
| `seq`, `seqReset n` | counter 1, 2, 3... within one render; `seqReset n` makes the next `seq` return `n` |

```yaml
- request:
    method: GET
    path: /v1/customers
  dynamic_response:
    engine: go_template_json
    script: |
      {
        "status": 200,
        "headers": {"Content-Type": "application/json"},
        "body": [
          {{- range $i, $n := until (atoi (default "3" (.Request.QueryParams.Get "limit"))) }}
          {{- if $i }},{{ end }}
          {"id": {{ seq }}, "name": "{{ fakeName }}", "email": "{{ fakeEmail }}"}
          {{- end }}
        ]
      }

- request:
    method: GET
    path: /v1/echo
  dynamic_response:
    engine: lua
    script: |
      return {
        status = 200,
        body = { path = request.path, method = request.method }
      }
```

In Lua the request is the global `request` with the JSON field names of the history entry
(`path`, `method`, `query_params`, `headers`, `body_string`, `body`). The `os`, `io`, `debug`
and `coroutine` libraries are not available.

### 5.9 Proxy

```yaml
proxy:
  host: http://payments-sandbox:8080   # request path and query are appended
  follow_redirect: false
  skip_verify_tls: false
  keep_host: false                     # forward the original Host header
  headers:                             # replace these request headers
    Authorization: Bearer test-token
  delay: 100ms
```

The upstream response (status, headers, body) is returned as is.

## 6. Consumer: `/api/consumer`

Captures messages from the queues in `consumer-config.yml`. Each consumer keeps its last 1000
messages in memory. Consumers are addressed by `name` (default `<exchange>:<queue>`).

### `GET /api/consumer/messages`

Query: `consumer` (optional; all when empty), `limit` (default 100, capped at 1000; the most
recent messages).

One consumer:

```json
{
  "consumer": "orders",
  "messages": [
    {"exchange": "orders", "queue": "stend.orders", "routing_key": "order.created",
     "headers": null, "body": "{\"id\": 42}", "timestamp": "2026-01-01T10:00:00Z"}
  ],
  "count": 1
}
```

All consumers: `{"orders": {"messages": [...], "count": 1}, ...}`.

`body` is the message body as a string; parse it in assertions, for example with Hurl's
`jsonpath "$.messages[0].body" jsonpath "$.id" == 42`. **400** invalid `limit`, **404** unknown
consumer.

### `GET /api/consumer/status`

```json
{"orders": {"exchange": "orders", "queue": "stend.orders", "routing_key": "order.#", "message_count": 1}}
```

### `POST /api/consumer/clear[?consumer=<name>]`

Drops captured messages of one consumer or of all.
**200** `{"status": "cleared", "consumer": "orders"}` or `{"status": "all cleared"}`; **404**
unknown consumer.

## 7. WebSocket: `/api/websocket`

Connects to Centrifugo as a user and records publications on one channel (last 1000 per
connection). Connections are keyed by `user_id`. The connection token has `sub = "user#<user_id>"`
and is signed with `CENTRIFUGO_TOKEN_SECRET`; subscription tokens are signed with
`CENTRIFUGO_SUBSCRIPTION_SECRET`.

### `POST /api/websocket/connect`

```json
{"user_id": 42, "channel": "user#42"}
```

- `user_id` is required and positive; `channel` defaults to `user#<user_id>`.
- **200** `{"status": "connected", "user_id": 42, "channel": "user#42"}`
- **400** invalid body or `user_id`; **409** this user is already connected; **500** token,
  connection or subscription error.

### `GET /api/websocket/messages?user_id=<id>`

```json
{"user_id": 42, "channel": "user#42",
 "messages": [{"channel": "user#42", "data": "{\"order_id\": 1}", "timestamp": "..."}], "count": 1}
```

**400** missing or invalid `user_id`; **404** the user is not connected.

### `DELETE /api/websocket/disconnect?user_id=<id>`

**200** `{"status": "disconnected", "user_id": 42}`; **400**; **404**.

### `GET /api/websocket/status`

```json
{"connections": [{"user_id": 42, "channel": "user#42", "message_count": 1}], "count": 1}
```

## 8. Docker: `/api/docker`

The routes work with the containers of the compose project `STEND_DOCKER_PROJECT` only, and
leave out the one-off containers of `docker compose run`. Errors for all of them: **400** invalid
request; **404** the project has no container of the service; **500** Docker API error.

### `POST /api/docker/exec`

Runs a command, without a shell, in the running container of a compose service, and waits for
it (up to 2 minutes).

```json
{"service": "orders-api", "cmd": ["/usr/bin/orders-api", "cleanup"]}
```

- **200** `{"exit_code": 0, "stdout": "...", "stderr": "..."}` for any exit code.
- **400** empty `service` or `cmd`; **409** the service is not running.

### `GET /api/docker/logs`

The log of the service's container as `text/plain`: stdout and stderr merged in the order they
were written. The container need not be running; for a scaled service the log is of one of its
containers.

| Parameter | Meaning |
|---|---|
| `service` | compose service, required |
| `since` | only lines written at or after it: an RFC 3339 time (`2026-01-02T15:04:05Z`; write `+` in an offset as `%2B`), a Unix time in seconds, or a duration back from now (`5m`) |
| `tail` | only the last N lines |

```hurl
GET http://{{stend_host}}/api/docker/logs?service=app&since={{started_at}}
HTTP 200
[Asserts]
body not contains "4111111111111111"
```

### `POST /api/docker/stop`, `POST /api/docker/start`

Stop or start every container of the service, to see how the rest of the environment copes
without it. Stop sends SIGTERM and kills the process after the container's stop timeout (10 s
unless compose sets `stop_grace_period`). A container already in the requested state stays as
it is. Start does not wait for the service to be ready: poll its health endpoint with `retry`.
Stopping the service stend itself runs in stops stend.

```json
{"service": "orders-api"}
```

- **200** `{"status": "ok", "containers": 1}`.

## 9. UI modules

These routes serve the browser UI (HTML fragments and server-sent events). They are listed for
completeness and are not a stable API.

Hurl runner, `/api/hurl` (`service=<name>` selects a service of the workspace; it may be omitted
when there is only one):

| Route | Purpose |
|---|---|
| `GET /api/hurl` | runner page; `suite=<name>` opens the panel of that suite and its overview, `file=<file.hurl>` (a file of the suite) its view instead |
| `GET /api/hurl/tree` | discovered workspace as JSON (services, suites, files) |
| `GET /api/hurl/nav` | navigation fragment |
| `GET /api/hurl/file`, `POST /api/hurl/file` | file view; create a file |
| `GET /api/hurl/run` | run view; `suite=<name>\|all` or `file=<path>`, optional `index=<n>` (one step), `mode=http` (no asserts) |
| `GET /api/hurl/events` | the run itself as server-sent events (`line`, `summary`, `report`, `done`) |
| `POST /api/hurl/save`, `/step`, `/check`, `/format` | save a file or one step; `hurlfmt --check`; `hurlfmt` |
| `GET /api/hurl/suite`, `POST /api/hurl/suite` | panel of a suite (`suite=<name>`, its files with their live results; `overview=1` adds its overview for the right panel, swapped out of band); create a suite |
| `GET /api/hurl/vars`, `POST /api/hurl/vars` | read and save `vars.env` |
| `GET /api/hurl/config`, `POST /api/hurl/config/file` | service `.env*` files and suite `vars.env` |
| `GET /api/hurl/doc`, `POST /api/hurl/doc` | suite description `doc.md` |
| `GET /api/hurl/case`, `POST /api/hurl/case` | case of a test, `<name>.json` beside it (`path=<file.hurl>`), or of a suite, its `suite.json` (`suite=<name>`): its card, with `edit=1` the form; write it |
| `GET /api/hurl/overview` | overview of a suite (`suite=<name>`): its case, then its tests with theirs |
| `GET /api/hurl/edit` | plain-text editor |
| `GET /api/hurl/report/` | latest HTML report, including `coverage/` when built: of the newer `index.html` of `<workspace>/report` (runs from the UI) and `<workspace>/host-report` (the report of the stand or of the project, mounted read-only) |
| `POST /api/hurl/progress` | a step of a run on the host (`stend suite` posts each one): paths relative to the project; the stend takes the service of that name or its only service, 404 for another; 204 |
| `GET /api/hurl/live` | every run, live, as server-sent events: the state of every file first, then each change as out-of-band swaps |

Scenario builder, `/api/scenario`:

| Route | Purpose |
|---|---|
| `GET /api/scenario`, `/edit`, `/import` | list, editor and import pages |
| `POST /api/scenario/mutate`, `/preview`, `/save`, `/run` | edit, preview the compiled `.hurl`, save, run |
| `GET /api/scenario/events` | run output as server-sent events |

## 10. Route index

```
API port (8081)
  GET    /                                    -> /api/mockserver/history
  GET    /api/plugins | /api/health | /api/info | /api/sleep?pause= | /api/docs
  GET    /assets/<file>

  QUERY  /api/querier                         POST /api/querier
  GET    /api/querier                         POST /api/querier/ui/{run,preview}

  POST   /api/publisher/publish               GET  /api/publisher/health
  GET    /api/consumer/messages               GET  /api/consumer/status
  POST   /api/consumer/clear
  POST   /api/websocket/connect               GET  /api/websocket/messages
  DELETE /api/websocket/disconnect            GET  /api/websocket/status
  POST   /api/docker/exec                     GET  /api/docker/logs
  POST   /api/docker/stop                     POST /api/docker/start

  mock server, JSON namespace /api/mockserver/api
  GET|POST /mocks   PUT|DELETE /mocks/{id}   POST /mocks/lock   POST /mocks/unlock
  GET    /history   /history/summary   /history/export
  GET|POST|PUT /sessions   POST /sessions/verify   GET /sessions/summary
  POST   /sessions/import   GET /sessions/export   POST /reset

  mock server, UI namespace /api/mockserver
  the same without GET /mocks and GET /history, plus pages, /fragments/*,
  POST /mocks/source, POST /mocks/reload

  /api/hurl/*, /api/scenario/*                UI modules (section 9)

Mock engine port (8080)
  ANY    /*                                   matched against the current session's mocks
```
