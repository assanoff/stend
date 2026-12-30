# stend HTTP API

Reference for every HTTP endpoint of `stend serve`, the sidecar of a stand (sections 1 to 11),
and of `stend server`, the server of the history of this machine (section 12). They are two
servers: neither serves the routes of the other. A running sidecar also renders a browsable
reference of its routes at `GET /api/docs`, built from the enabled modules.

stend has no authentication, executes arbitrary SQL and can exec into containers. Run it only on
a local machine or in CI, never on an untrusted network.

## 1. Ports and conventions

| Port | Listener | Serves |
|---|---|---|
| `8081` (`STEND_PORT`) | API server | `/api/*`, the UI and embedded assets under `/assets/` |
| `8080` (fixed) | mock engine | every HTTP request and gRPC call, matched against the mocks of the current session (sections 5.5 and 5.10) |

Both listen on `STEND_HOST` (`--host`): `127.0.0.1` by default, every address in the image of stend.

- Module routes are mounted under `/api/<module>` on the API port. A disabled module has no
  routes (404). See [sidecar.md](sidecar.md#modules) for when each module is enabled.
- Requests and responses are JSON unless stated otherwise. Errors are `{"error": "..."}`; the
  mock server uses `{"message": "..."}`.
- Every API request is access-logged; a panicking handler returns 500. No CORS headers are set.
- A request that a page of another origin makes in a browser gets **403** on the API port, whatever
  its method, unless it opens a page in a tab: `{"error": "a page of another origin cannot use
  stend, only open it in a tab"}`. Clients that are no browser, as curl and Hurl, send none of the
  headers that tell it (`Sec-Fetch-Site`, `Origin`) and are not affected; section 12 lists them.
- A request to a host name that a public site may have gets **421** on the API port, from any
  client: [sidecar.md](sidecar.md#host-names) says which names pass and how to allow another.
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

`version` is that of the build, as `stend version` prints it on the same binary.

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
| `rows` | insert | rows to insert; every row must have the keys of the first row, no more and no less |
| `on_conflict` | insert | empty or `do_nothing` (`ON CONFLICT DO NOTHING`) |
| `set` | update | columns to set |
| `tables` | truncate | tables to truncate (or a single `table`) |
| `restart_identity` | truncate | add `RESTART IDENTITY` (resets sequences) |
| `sql` | raw | SQL text with positional `$1..$n` placeholders |
| `encoding` | raw | `plain` (default) or `base64` (`sql` is base64-encoded) |
| `args` | raw | values for the placeholders |

`where` operators: `eq`, `neq`, `lt`, `lte`, `gt`, `gte`, `like`, `ilike`, `isnull`,
`isnotnull` (no `value`), `in` and `notin` (non-empty array), `between` (`[lo, hi]`). An empty
`op` means `eq`. A value that is `null` or missing is a **400**, also inside a list: in SQL a
comparison with `NULL` is never true. For nested conditions use `raw`. An `update` without `where`
updates every row.

A field the model does not have is a **400** that names it, so a misspelled `where` does not update
the whole table.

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
    mocks are written back to the `STEND_INITIAL_MOCKS` file (when it is set). A write that would
    erase mocks the session does not have is refused: the file has an error, or a mock that somebody
    added since, or the session was reset or is a new one, through either namespace. Such a change
    is not made, and the answer is a **409** with the reason; load the file, corrected if need be.
    `POST /mocks?reset=true` replaces the mocks that stend had loaded.
- Request bodies: JSON with `Content-Type: application/json`, YAML with `application/x-yaml` or
  no `Content-Type`: one document, a second after `---` is a **400**.
- Responses are JSON; send `Accept: application/x-yaml` to get YAML. Errors are
  `{"message": "..."}`.

### 5.2 Admin endpoints

Paths are relative to `/api/mockserver/api`. Unless noted, the same path also exists under
`/api/mockserver`.

| Method and path | Query | Body | Response |
|---|---|---|---|
| `GET /mocks` (only under `/api`) | `session`, `id` | - | mocks of the session (or the one with `id`) |
| `POST /mocks` | `reset=true`, `session=<name>` | Mock or list of Mocks | all mocks of the current session |
| `PUT /mocks/{id}` | `session` | Mock | the updated mock; it keeps its `context` when the body has none; **404** unknown id |
| `DELETE /mocks/{id}` | `session` | - | **204** |
| `POST /mocks/reload` (only under `/api/mockserver`) | - | - | the mocks of the current session are replaced by those of the mocks file; HTML, so check the status: **409** when the file is not loaded whole |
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
| `POST /sessions/import` | - | JSON list of sessions | replaces all sessions; returns their summaries. An `id` that cannot name a directory (empty, `.`, `..`, with `/` or `\`, or `sessions.yml`) is **400**, and nothing is replaced |
| `GET /sessions/export` | `session` | - | one session or all, as a file download |
| `POST /reset` | `force=true` | - | `{"message": "Reset successful"}` |

Details:

- `POST /mocks`: `reset=true` resets first (as `POST /reset`); `session=<name>` first starts a new
  session with that name. A mock that is not valid is a 400 for the whole request, which then changes
  nothing; `message` says what is wrong and where. Each mock gets an id in `state.id`. One mock may
  be sent as a JSON object, which means the same as in a list. More JSON after the list or the
  object is a 400. An object with dotted keys, such as `{"request.path": "/x"}`, and a form-encoded
  body are a short form. It has only `request.method` (default `GET`), `request.path`, `response.status`,
  `response.body` and `context.times`.
- `GET /history` filters: `path` is a regular expression on the request path, `method` a method
  in any case, `status` an exact response status, `only_failed=true` keeps responses with status
  400 and above. `limit` keeps the first N matching entries in arrival order: 200 by default,
  values outside 1-1000 fall back to 200.
- `POST /reset` removes all sessions and their history and starts a new session that keeps the
  locked mocks; with `force=true` locked mocks are dropped too.
- `POST /mocks/reload` keeps the history. After `POST /reset` it brings back the mocks of the file:
  [the start of a test that counts requests](tests.md#mocks-and-their-history). Without a mocks file
  it changes nothing and answers 200.

UI-only routes under `/api/mockserver` (HTML):

| Route | Purpose |
|---|---|
| `GET /api/mockserver`, `/history`, `/mocks`, `/visualize` | pages |
| `GET /api/mockserver/fragments/{history-list, history-detail, mocks-list, mock-editor, mocks-source, sessions-list, session-summary, session-verify, import-modal, visualization, initial-status}` | htmx fragments |
| `POST /api/mockserver/fragments/session-verify`, `POST /api/mockserver/fragments/import` | verify, import sessions |
| `POST /api/mockserver/mocks/source` | save raw YAML to the mocks file and reload the session |
| `POST /api/mockserver/fragments/mock`, `PUT /api/mockserver/fragments/mock/{id}` | mock editor: create / update a mock from the editor form (flat JSON); answers HTML, 4xx with an alert. A header with several values has a row for each. An update keeps the conditions on body fields unless the form sets a body matcher, and `context.times` when the form has no such field |
| `POST /api/mockserver/fragments/mock/{id}/lock`, `.../unlock` | lock / unlock a mock of the current session; answers its card |

`mocks/source` and `mocks/reload` answer a **409** with the line and the reason when the file is not
loaded whole. As at the start of a stand, a mock without an answer or with an unknown engine is
skipped and the others are loaded; an error in the YAML or in a matcher loads nothing, and
`mocks/source` does not save such a text. It takes the YAML as the body, whatever its
`Content-Type` (`curl --data-binary @mocks.yml`), or as the form field `raw`. An empty text and a form
that cannot be read are a **400**, and nothing is saved; `[]` is a file without mocks.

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

The same mock in JSON, as `POST /mocks` takes it:

```json
[{
  "request": {"method": "POST", "path": "/v1/payments"},
  "response": {"status": 201, "headers": {"Content-Type": ["application/json"]},
               "body": "{\"payment_id\": \"pay-1\"}", "delay": 50000000},
  "context": {"times": 1}
}]
```

In JSON, durations (`delay`, `delay.min`, `delay.max`) are integers in nanoseconds; YAML accepts Go
duration strings such as `250ms`. Header values may be a string or a list. The server adds
`state` (`id`, `times_count`, `locked`, `creation_date`).

### 5.4 Matching

- A matcher is either a plain string (`ShouldEqual`) or `{matcher, value}`.
- Matchers: `ShouldEqual`, `ShouldNotEqual`, `ShouldMatch`, `ShouldNotMatch` (Go regular
  expressions), `ShouldContainSubstring`, `ShouldNotContainSubstring`, `ShouldStartWith`,
  `ShouldNotStartWith`, `ShouldEndWith`, `ShouldNotEndWith`, `ShouldBeEmpty`,
  `ShouldNotBeEmpty`, `ShouldEqualJSON`, `ShouldResemble` and `ShouldNotResemble` (the same as
  `ShouldEqual` and `ShouldNotEqual`). `ShouldAlmostEqual` and `ShouldNotAlmostEqual` are accepted
  and never match.
- `headers` and `query_params` map a name to one matcher or a list. Every listed name must be
  present, and every matcher of a name must match at least one of its values. Header names are
  compared in canonical form (`X-Request-Id`, not `x-request-id`).
- `body` is either one matcher for the whole raw body, or a map from a path in a JSON object to a
  matcher on the value there, as text: `customer.id`, `items[0].sku`, `meta[a.b]` for a key with
  dots. A path that is not there is the empty string. Of a form-encoded body
  (`application/x-www-form-urlencoded`) every value is a list: `sku[0]`.
- `path` is matched against the escaped request path, without the query string.

### 5.5 Mock engine (port 8080)

Every request to port `8080`, any method and path, is matched against the mocks of the current
session. Newer mocks are checked first; the first match wins.

1. A matching mock whose `context.times` is reached is skipped.
2. The selected mock's `state.times_count` is incremented and its response is produced:
   `response` as written, `dynamic_response` rendered (5.8), or `proxy` forwarded (5.9).
3. The delay is applied: a fixed value, or a random value between `min` and `max`.

A mock that fails to give its answer (601, 602, 603) keeps its `times`.

Status codes of the engine itself:

| Status | Meaning | Body |
|---|---|---|
| 666 | no mock matched | `{"message": "No mock found matching the request", "request": {...}}` |
| 666 | only exhausted mocks matched | `{"message": "Matching mock found but was exceeded", "request": {...}, "nearest": [...]}` |
| 601 | dynamic response failed | `{"message": "Error during template engine execution: ...", "request": {...}}` |
| 601 | the mock has a `status` that HTTP does not have, such as 42 | `{"message": "The mock has a status HTTP does not have: 42", "request": {...}}` |
| 602 | proxy request failed | `{"message": "Error during request redirection: ...", "request": {...}}` |
| 603 | a gRPC call has no answer (5.10); only in the history | `{"message": "Error during gRPC answering: ...", "request": {...}}` |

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

Typical assertion in Hurl. The history holds the requests of every test since the last reset, so a
file that counts them starts [with a clean one](tests.md#mocks-and-their-history):

```hurl
GET http://{{stend_host}}/api/mockserver/api/history
[Query]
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
`body`, optional `delay`: a duration in YAML, nanoseconds in JSON, `{min = ..., max = ...}` of
either in Lua.

| Engine | Script output |
|---|---|
| `go_template`, `go_template_yaml` | Go template rendering a YAML response |
| `go_template_json` | Go template rendering a JSON response; a non-string `body` is serialised to JSON |
| `lua` | Lua script that returns a table; a table `body` is serialised to JSON, and so is a part of the request, such as `request.body.order` |

An output that is not such a response is a 601 with the reason: YAML that does not parse, a `status`
that is not a number, a `body` list with a hole.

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
(`path`, `method`, `query_params`, `headers`, `body_string`, `body`). A number of Lua holds integers
up to 2^53: take a longer id from `body_string`, or answer with the object it is in. The `os`, `io`, `debug`
and `coroutine` libraries are not available. A script that runs longer than 3 seconds is stopped,
and the answer is 601.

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

The upstream response (status, headers, body) is returned as is. A gRPC call cannot be passed on.

### 5.10 gRPC calls

The mock engine answers unary gRPC calls on port `8080`, over HTTP/2 without TLS (h2c); a call may
be compressed with gzip. The types of the messages come from the descriptor sets beside the
`STEND_INITIAL_MOCKS` file, every `*.binpb` there, or in `mocks/` of the working directory without
that file. They are read at every call. The standard error details (`google.rpc.*`), the well-known
types and `grpc.health.v1.Health` need no set. [sidecar.md](sidecar.md#grpc-upstreams) shows how to
make one.

A call is matched, and recorded, as a request:

| Field | Holds |
|---|---|
| `method`, `path` | `POST`, `/<package>.<Service>/<Method>` |
| `headers` | the metadata, in canonical form (`X-Request-Id`); `-bin` values in base64; `Host` is the name the client calls |
| `body` | the message as JSON: names in lowerCamelCase, default values written, `int64` as a string. An unset `optional` field is left out and matches `ShouldBeEmpty`. The types are as in [section 9](#9-grpc-apigrpc) |

A mock answers it with the same fields as an HTTP request:

| Field of `response` | Meaning |
|---|---|
| `body` | the answer message as JSON; none is the empty message; an unknown field is an error. With an error status: the list of its details, each with its `@type` |
| `headers` | the metadata; the value of a `-bin` name is base64; `Content-Type` is ignored |
| `headers`: `grpc-status` | the name of the code, `NOT_FOUND`, or its number; none is `OK` |
| `headers`: `grpc-message` | the message of the status |
| `delay` | as for HTTP; when the deadline of the client is shorter, it gets `DEADLINE_EXCEEDED`, and the history shows the answer it did not wait for |
| `status` | leave it out: any value but 200 is an error |

`dynamic_response` returns the same fields. A rule with conditions on metadata and nested fields:

```yaml
- request:
    path: /prices.v1.Prices/Get
    headers: { Authorization: Bearer secret }
    body:
      sku: gold-tea
      deliverTo.city: Berlin
      lines[0].quantity: { matcher: ShouldMatch, value: "^[1-9]$" }
  response:
    headers: { x-request-id: r-42 }
    body: '{"priceCents": "99000", "validUntil": "2026-12-31T00:00:00Z"}'
    delay: 50ms
```

A call that a mock answered has `response.status` 200 in the history, also when `grpc-status` is an
error: assert on `response.headers['Grpc-Status'][0]`; `only_failed` does not find it, and the UI
shows the code beside the 200. When the mock itself has no answer, the client gets a code of gRPC
with a message that starts with `stend:`, and the history a status above 600, so `sessions/verify`
reports it:

| When | The client gets | History |
|---|---|---|
| no mock matched, or its `times` are used up | `UNIMPLEMENTED` | 666 |
| the dynamic response failed | `INTERNAL` | 601 |
| unknown service or method, a streaming method, a `body` that is not the message, a wrong `grpc-status`, an HTTP status, a proxy | `INTERNAL` | 603 |
| a request over 4 MiB | `RESOURCE_EXHAUSTED`, without `stend:` | 603 |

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
     "headers": {}, "body": "{\"id\": 42}", "timestamp": "2026-01-01T10:00:00Z"}
  ],
  "count": 1
}
```

All consumers: `{"orders": {"messages": [...], "count": 1}, ...}`.

`body` is the message body as a string; parse it in assertions, for example with Hurl's
`jsonpath "$.messages[0].body" jsonpath "$.id" == 42`. **400** invalid `limit`, **404** unknown
consumer, **500** with the reason when the consumer has stopped: RabbitMQ refused its exchange or its
queue, as when the exchange exists with another `exchange_type`. Without `consumer` one that has
stopped is enough. `/api/health` is then 503.

### `GET /api/consumer/status`

```json
{"orders": {"exchange": "orders", "queue": "stend.orders", "routing_key": "order.#", "message_count": 1}}
```

**500** when a consumer has stopped, as above.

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
- **200** `{"status": "connected", "user_id": 42, "channel": "user#42"}`, once Centrifugo has taken the
  subscription: a message sent after the answer is recorded.
- **400** invalid body or `user_id`; **409** this user is already connected; **500** token,
  connection or subscription error, with the reason, also when Centrifugo is silent for 5 s.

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

## 9. gRPC: `/api/grpc`

Calls the gRPC server of the service under test with JSON, so that a hurl file can test it. On when
`GRPC_TARGET` is set; [sidecar.md](sidecar.md#grpc-bridge) has the config and examples. The bridge
calls that one address, over plaintext HTTP/2, and no request can change it. It makes unary calls
only.

### `POST /api/grpc/{service}/{method}`

The full name of the service with its package, then the method, both as in the `.proto`:
`/api/grpc/shop.v1.Orders/Create`.

| Header | Meaning |
|---|---|
| `x-grpc-meta-<name>` | metadata `<name>`, in lower case; a repeated header is several values. The value of a name that ends in `-bin` is standard base64 with padding, sent as bytes |
| `x-grpc-timeout` | the deadline of the call, a Go duration such as `500ms`; default `10s`, at most `1m`. The service gets it too |
| any other `x-grpc-*` | **400**, also `x-grpc-meta-` without a name |

gRPC sets the metadata `grpc-*`, `te`, `content-type` and `user-agent` itself: as `x-grpc-meta-`
they are a **400**.

The body is the request message in the JSON mapping of protobuf, at most 4 MiB. An empty body is
the empty message, and an unknown field is a **400**. `Content-Type` is not looked at.

| Type | In the request | In the answer |
|---|---|---|
| field names | `totalCents` or `total_cents` | `totalCents` |
| enum | the name or the number | the name; the number when it has none |
| `int64`, `uint64` | a string or a number | a string: `"1350"` |
| `bytes` | base64 | standard base64 |
| `Timestamp`, `Duration` | `"2026-12-27T10:00:00Z"`, `"1.5s"` | the same; fractions have 3, 6 or 9 digits: `"1.500s"` |
| `FieldMask` | `"sku,totalCents"` | the same |
| wrappers, `Struct`, `Value` | the plain JSON value | the same |
| `Any` | `{"@type": "type.googleapis.com/<message>", ...}` | the same |

Fields with their default value are in the answer (`0`, `""`, `[]`); messages and `optional` fields
that are not set are left out.

### Answer

**200** says that the call was made; `code` says how it ended. The answer always has these six
fields:

```json
{
  "code": "INVALID_ARGUMENT",
  "message": "bad order",
  "details": [
    {"@type": "type.googleapis.com/google.rpc.BadRequest",
     "fieldViolations": [{"field": "quantity", "description": "1 to 1000", "reason": ""}]}
  ],
  "headers": {},
  "trailers": {"content-type": ["application/grpc"],
               "grpc-status-details-bin": ["CAMSCWJhZCBvcmRlchpE..."]},
  "body": null
}
```

| Field | Holds |
|---|---|
| `code` | the name of the gRPC code, `OK` included; an unknown code is its number as a string |
| `message` | the message of the status, `""` for `OK` |
| `details` | the details of the status (`google.rpc.Status`); one of a type nobody knows is `{"@type": "...", "value": "<base64>"}` |
| `headers`, `trailers` | the metadata as received: name to list of values, those of `-bin` names in base64. A server that refuses at once sends one block, which gRPC counts as trailers. A status with details is there too, as `grpc-status-details-bin` |
| `body` | the answer message; `null` when `code` is not `OK` |

The client makes some codes itself: `DEADLINE_EXCEEDED`, `UNAVAILABLE` when the connection breaks
during the call, `RESOURCE_EXHAUSTED` for an answer over 4 MiB, `INTERNAL` for metadata that is not
printable ASCII. Their `message` may change with a release: assert on `code`.

### Errors

Any other status is an error of the bridge, `{"error": "..."}`. The call was not made, but for the
last row.

| Status | When | `error` |
|---|---|---|
| **400** | a header | `x-grpc-timeout: want a duration up to 1m, such as 500ms` |
| | | `unknown header x-grpc-target: want x-grpc-timeout or x-grpc-meta-<name>` |
| | | `x-grpc-meta-trace-bin: want base64` |
| | | `x-grpc-meta-user-agent: gRPC sets this metadata itself` |
| **400** | the body | `the body is not a shop.v1.CreateRequest: ...` |
| | a body over 4 MiB | `read the request: http: request body too large` |
| **400** | a streaming method | `shop.v1.Orders/Watch is a streaming method: the bridge makes unary calls` |
| **404** | no such service | `service shop.Orders: not found` |
| **404** | no such method | `method create of shop.v1.Orders: not found; it has Create, Get` |
| **502** | no connection | `connect to app:9090: ...` |
| **502** | no reflection | `descriptors of shop.v1.Orders: the server has no reflection: turn it on in the stand, or set GRPC_DESCRIPTORS` |
| **500** | the descriptor set cannot be read, or lacks an import | `descriptors of shop.v1.Orders: read descriptor set mocks/orders.binpb: ...` |
| **500** | an `Any` of an unknown type in the answer | `write the answer as JSON: ...` |

Connecting and reading the descriptors have 5 s together, outside `x-grpc-timeout`: a deadline of
100 ms tests the service, not the reflection.

## 10. UI modules

These routes serve the browser UI (HTML fragments and server-sent events). They are listed for
completeness and are not a stable API.

Hurl runner, `/api/hurl` (`service=<name>` selects a service of the workspace; it may be omitted
when there is only one):

| Route | Purpose |
|---|---|
| `GET /api/hurl` | runner page; `suite=<name>` opens the panel of that suite and its overview, `file=<file.hurl>` (a file of the suite) its view instead |
| `GET /api/hurl/tree` | discovered workspace as JSON (services, suites, files); `error` of a service says which of its tests cannot be read |
| `GET /api/hurl/nav` | navigation fragment |
| `GET /api/hurl/file`, `POST /api/hurl/file` | file view; create a file |
| `GET /api/hurl/run` | run view; `suite=<name>\|all` or `file=<path>`, optional `index=<n>` (one step), `mode=http` (no asserts), `reset=none` (on the current data) |
| `GET /api/hurl/events` | the run itself, with the parameters of the run view, as server-sent events (`line`, `summary`, `report`, `done`). It applies the `none` and `truncate` resets of `suite.conf`, a file the `before` of its suite; with `reset=none`, `index` or `mode=http` none. A suite that needs `remigrate` or a seed does not start without `reset=none`: the events say what it needs and the `stend suite` command that runs it |
| `POST /api/hurl/save`, `/step`, `/check`, `/format` | save a file or one step (`hash`, the SHA-256 of the text that was opened, is optional: 409 when the file is another by now); a check of the syntax; `hurlfmt`. The formatting is never a reason to refuse a text |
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
| `POST /api/scenario/mutate`, `/preview`, `/save`, `/run` | edit, preview the compiled `.hurl`, save, run. A step `ref` that is not a `.hurl` file inside `tests/` is **400** |
| `GET /api/scenario/events` | run output as server-sent events |

## 11. Route index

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
  POST   /api/grpc/{service}/{method}

  mock server, JSON namespace /api/mockserver/api
  GET|POST /mocks   PUT|DELETE /mocks/{id}   POST /mocks/lock   POST /mocks/unlock
  GET    /history   /history/summary   /history/export
  GET|POST|PUT /sessions   POST /sessions/verify   GET /sessions/summary
  POST   /sessions/import   GET /sessions/export   POST /reset

  mock server, UI namespace /api/mockserver
  the same without GET /mocks and GET /history, plus POST /mocks/reload (5.2),
  and for the UI only pages, /fragments/*, POST /mocks/source

  /api/hurl/*, /api/scenario/*                UI modules (section 10)

Mock engine port (8080)
  ANY    /*                                   matched against the current session's mocks
```

## 12. stend server

`stend server` shows the history of the runs of this machine (`~/.stend/`, or `STEND_HOME`) in a
browser and through the JSON API below. It listens on `127.0.0.1:7070` (`--addr`,
`STEND_SERVER_ADDR`). The history is written by `stend suite`, `stend test` and the commands of
the history, so what the server answers may change between two requests without a request to
it.

### 12.1 Conventions

- **No authentication.** The server listens only on a loopback address, as `127.0.0.1`, `[::1]`
  or `localhost`; it refuses to start on any other, also on a name that resolves to another
  address.
- **By host.** A request goes by its `Host` first, lower-cased, without its port:
  - `localhost` and every loopback address (`127.0.0.0/8`, `[::1]`): the routes of this section;
  - `<project>.localhost`, `<name>.<project>.localhost`: the UI of a stand (section 12.7);
  - any other: **421** `{"error": "unknown host \"example.com\": stend server answers at
    localhost and its loopback addresses, as 127.0.0.1 and [::1], and the UI of a stand at
    <project>.localhost"}`. A page of another site whose name was made to resolve to this
    machine cannot read the server.
- **Cross-origin requests.** A request that changes something (any method but `GET`, `HEAD` and
  `OPTIONS`) that a page of another origin sends, as its `Sec-Fetch-Site` or `Origin` header
  shows, gets **403** on the routes of this section: `{"error": "a page of another origin cannot
  change the history of stend server"}`. On the UI of a stand any request of such a page does,
  a read too (section 12.7). A request without those headers, as curl sends it, passes.
- Requests and responses are JSON, bodies up to 1 MiB; an empty body takes the defaults.
  Errors are `{"error": "..."}` with the status of their kind: **400** bad input, **404** not
  found, **409** a change the state of the history refuses, **500** anything else, which the
  server logs. Times are RFC 3339 in UTC, to the millisecond, with trailing zeros dropped:
  `09:59:02Z`, `09:59:02.5Z`, `09:59:02.551Z`.
- Run ids are 16 characters of `[A-Z2-7]`; the API takes whole ids only (the CLI also takes the
  start of one). Environment ids are `stend-<project>[_<name>]`.
- Before it reads runs, the server marks `interrupted` the running runs whose process gave no
  heartbeat for 60 seconds, so none of them shows `running`.
- Every request is access-logged (JSON on stdout); a panicking handler returns 500.

### 12.2 `GET /health`

```json
{"pid": 41237}
```

`pid` is the process of the server. `stend server status`, `stop` and `restart` compare it with
`server.json` of stend's home, to know that the server which answers is the one named there.

### 12.3 Projects

A project is recorded by its first run, or by `POST /api/projects` (`stend project add`).

```json
{"name": "orders-api", "dir": "/home/me/src/orders-api", "manifest": true,
 "added_at": "2026-12-19T09:58:05.496Z"}
```

- `name`: the `project` of `.stend/stend.yaml`, or without one the name of the directory.
- `dir`: the directory its last run or `POST /api/projects` came from: the one that holds
  `.stend/`, or without a manifest the working directory of the run.
- `manifest`: `dir` has `.stend/stend.yaml`.

#### `GET /api/projects`

**200** `{"projects": [...]}`: the projects not removed, by name.

#### `POST /api/projects`

```json
{"dir": "/home/me/src/orders-api/e2e"}
```

Adds the project of `dir`, an absolute path of a directory: the manifest is looked for upwards
from it, as the commands do. A directory without one is accepted as a project of the history
only (`manifest: false`), named after it. Adding a project again updates its directory and
brings it back after a removal.

- **200** the project.
- **400** `dir` missing, not absolute, not a directory, or a manifest that does not load.

#### `DELETE /api/projects/{name}`

Hides the project from `GET /api/projects`; its runs stay, and its next run brings it back.

- **204**.
- **404** `{"error": "no project orders-api"}`.
- **409** while it has a running run: `{"error": "project orders-api has 2 runs running: wait
  for them to end, or stop them"}`.

### 12.4 Runs

```json
{
  "id": "NAGUDZL4DFSZGTEQ",
  "project": "orders-api",
  "dir": "/home/me/src/orders-api",
  "stand": "stend-orders-api",
  "name": "",
  "status": "failed",
  "trigger": "cli",
  "revision": "9cda13c0b1e5d8f3a3c2f1e0d9b8a7c6b5a4f3e2",
  "dirty": false,
  "stend_version": "v0.3.0",
  "total": 9,
  "passed": 8,
  "failed": 1,
  "pid": 41230,
  "created_at": "2026-12-19T09:58:13.303Z",
  "started_at": "2026-12-19T09:58:14.010Z",
  "finished_at": "2026-12-19T09:59:02.551Z",
  "updated_at": "2026-12-19T09:59:02.551Z"
}
```

| Field | Meaning |
|---|---|
| `stand`, `name` | the stand, `stend-<project>[_<name>]`, and its copy name (`""` for the default stand); both `""` for a run without a manifest |
| `status` | `running`, `passed`, `failed`, `aborted` or `interrupted` |
| `trigger` | `cli`: `stend suite` or `stend test` |
| `revision`, `dirty` | git `HEAD` of the sources (`""` outside git) and whether tracked files had changes, when it started |
| `total`, `passed`, `failed` | file runs: files times matrix variants |
| `pid` | the process that executes it |
| `error` | why it ended `aborted` or `interrupted`, or why a run that `passed` or `failed` has no whole report; omitted when empty |
| `finished_at` | omitted until it ends |
| `updated_at` | its latest write |

A run leaves `running` once: `passed`, `failed`, `aborted` (an error or Ctrl-C) or
`interrupted` (no heartbeat for 60 seconds).

Runs of an [older stend](history.md#what-is-recorded) may also have the status `canceled`, the
trigger `rerun` or `ui`, `rerun_of` (the run they repeat), a `log.txt`, and no `started_at`.

#### `GET /api/runs?project=&status=&limit=`

**200** `{"runs": [...]}`: newest first, without their results. `project` and `status` filter;
`limit` is how many, 100 by default, `0` for all.

- **400** `{"error": "status x: want running, passed, failed, aborted, canceled or
  interrupted"}`, `{"error": "limit -1: want a number, 0 for all the runs"}`.

#### `GET /api/runs/{id}`

**200** the run with `"results"`, in the order they ran (`[]` until the first):

```json
{"seq": 1, "file": "tests/01.orders/01.create.hurl", "test_id": "orders/create[locale=de]",
 "variant": "locale=de", "ok": true, "time_ms": 412, "asserts_ok": 5, "asserts": 5}
```

`test_id` names the test across runs: the path without `tests/`, the `NN.` prefixes and
`.hurl`, with the matrix variant in brackets. `variant` is omitted outside a matrix.

- **404** `{"error": "no run NAGUDZL4DFSZGTEQ"}`.

### 12.5 Environments

An environment is a stand a run of a manifest ran on.

```json
{"id": "stend-orders-api", "dir": "/home/me/src/orders-api", "name": "", "state": "down",
 "message": "the stand stend-orders-api is not up: stend up starts it",
 "updated_at": "2026-12-19T09:59:02.551Z"}
```

- `dir`, `name`: the project directory of its last run and its copy name.
- `state`: looked up on this machine when asked, four stands at a time and 10 seconds at most a
  stand: `up` (its sidecar runs), `down` (not up), `foreign` (its containers are those of another
  checkout) or `error` (its manifest does not load, its directory is gone or is now another
  project, or Docker does not answer). `message` says why it is not up; omitted when up.

#### `GET /api/envs`

**200** `{"envs": [...]}`, by id.

### 12.6 Files of a run

| Route | Serves |
|---|---|
| `GET /runs/{id}/report/...` | the copy of the HTML report of the run, `index.html` and `report.json` among them |
| `GET /runs/{id}/coverage/...` | the copy of its coverage report |
| `GET /runs/{id}/log.txt` | the output of a run of an older stend, `text/plain; charset=utf-8` |

The files are those of `~/.stend/runs/<id>/`, until `--retention` removes them. Answers carry
`X-Content-Type-Options: nosniff` and `Content-Security-Policy: sandbox allow-scripts`: a page
of a run runs its scripts in an origin of its own, so it cannot use the API of the server. A
run id of another form, a file that is not kept, or a path or symbolic link that leads out of the
directory of the run is a plain-text **404**.

### 12.7 The UI of a stand

The UI of a stand is its sidecar's, served at a host of its own, because the sidecar's pages
link to each other by absolute paths:

| Host | Stand |
|---|---|
| `<project>.localhost[:port]` | `stend-<project>`, the default stand |
| `<name>.<project>.localhost[:port]` | `stend-<project>_<name>`, the copy `<name>` |

Browsers resolve every name below `localhost` to the loopback address by themselves; Safari may
not, and then needs the name in `/etc/hosts`. A request to such a host goes to the port the
sidecar publishes on this machine with its method, path, query, body and `Host` untouched, and
`X-Forwarded-For`, `X-Forwarded-Host` and `X-Forwarded-Proto` set (those of the request are
dropped); the answer streams back as the sidecar writes it, so the sidecar's server-sent events
work. The sidecar of a stand is looked up again after 5 seconds.

A page of another origin cannot use the UI of a stand, whatever the method, because some reads
of the sidecar act: `GET /api/hurl/events` runs the suites against the stand,
`GET /api/scenario/events` a scenario. Its request is refused with **403** `{"error": "a page
of another origin cannot use the UI of a stand, only open it in a tab"}` and does not reach
the sidecar when it has:

- `Sec-Fetch-Site: cross-site` or `same-site` (the pages of the server at `localhost` give
  either), unless it is a top-level navigation: `GET` with `Sec-Fetch-Mode: navigate` and
  `Sec-Fetch-Dest: document`, as a link opened in a tab or the redirect of `/envs/{id}/`
  sends, to another path than `.../events`. So a frame, an image, a `fetch`, an
  `EventSource`, a form posted in a tab and a link to a run are refused;
- an `Origin` whose host is not the `Host` of the request, `null` included.

The sidecar's own pages (`Sec-Fetch-Site: same-origin`: its htmx requests and live streams), an
address typed in the browser (`none`), a link opened in a tab and a request without those
headers, as curl, hurl and stend send, pass. A browser that sends neither header cannot be told
apart and passes too.

When the UI cannot be shown, the answer is an HTML page that says why, with the command that
starts it (`stend -C <dir> up [--name N]`), and that loads again every 5 seconds
(`Cache-Control: no-store`):

- **404** a stand the history does not know;
- **503** a stand that is not up, one of another checkout, or a server that is stopping;
- **502** a manifest that does not load, Docker that does not answer, or a sidecar that does
  not answer.

A host below `localhost` of another form (more labels, `_`, the copy name `default`) is **421**.

#### `GET /envs/{id}/...`

**302** to the same path below the host of the stand, with the port of the request:
`/envs/stend-orders-api_b/api/mockserver/history?x=1` goes to
`http://b.orders-api.localhost:7070/api/mockserver/history?x=1`. `/envs/{id}` goes to
`/envs/{id}/`. **404** plain text `no stand stend-orders-api in the history` for an id that is
not one of a stand or that the history does not know.

### 12.8 Live events: `GET /events`

Server-sent events of HTML fragments that htmx swaps into the pages while the history changes.
The server reads the history once a second while a page listens. They are listed for
completeness and are not a stable API; the contract between the streams and the pages is the
comment at the top of `internal/server/events.go`.

| Query | Stream |
|---|---|
| `?run=<id>` | the page of a run: the parts `status`, `inputs`, `files` and `results`, then those that change |
| `?page=runs[&project=&status=&limit=]` | the runs page, with the filter of `GET /api/runs`: the whole list, then the rows that change |
| `?page=envs` | the environments page: the whole list, then the rows that change; the state of every stand is looked up again every 15 seconds |

Every message is unnamed. A stream starts with the whole state of its page, so a page that
connects again is whole again. **400** another query, **404** an unknown run, **503** a server
that is stopping.

### 12.9 Pages

| Route | Page |
|---|---|
| `GET /` | redirects (302) to `/projects` |
| `GET /projects` | the projects with their last run |
| `POST /projects` | the form that adds a project (`dir`, form-encoded): the page again, with a notice, or with the error and **400** |
| `GET /runs?project=&status=&limit=` | the runs, live; **400** for a bad filter |
| `GET /runs/{id}` | a run, live; **404** for an unknown run |
| `GET /envs` | the environments, live |
| `GET /assets/<file>` | the embedded assets of the UI, as on the sidecar (`Cache-Control: no-cache`) |

### 12.10 Route index

```
stend server (127.0.0.1:7070), hosts localhost, 127.0.0.1, [::1]
  GET    /health
  GET    /api/projects                        POST   /api/projects
  DELETE /api/projects/{name}
  GET    /api/runs?project=&status=&limit=    GET    /api/runs/{id}
  GET    /api/envs
  GET    /runs/{id}/report/...  /runs/{id}/coverage/...  /runs/{id}/log.txt
  GET    /envs/{id}/...                       -> the host of the stand
  GET    /events?run=<id> | ?page=runs | ?page=envs
  GET    /  /projects  /runs  /runs/{id}  /envs  /assets/<file>
  POST   /projects

hosts <project>.localhost, <name>.<project>.localhost
  ANY    /*                                   the sidecar of the stand
```
