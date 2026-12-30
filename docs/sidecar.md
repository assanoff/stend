# The sidecar

The sidecar is stend inside the stand: the mock server, access to the database and the broker, and
the UI. Tests reach it over HTTP, you reach it with the client commands and a browser.

It has no authentication: whoever reaches its port can run SQL, publish messages and change the
mocks. `stend up` publishes that port on 127.0.0.1 only. [SECURITY.md](../SECURITY.md) says what
else to keep in mind.

## Use it from the command line

```sh
stend mocks list                                  # the mocks of the current session
stend mocks load --reset mocks/mocks.yml          # replace them from a YAML or JSON file
stend mocks reset                                 # reset the sessions; --force drops locked mocks
stend db query "SELECT * FROM orders"             # read-only SQL, prints the rows as JSON
stend db exec "UPDATE orders SET quantity = 2"    # SQL that changes data, prints rows_affected
stend db truncate orders --restart-identity       # TRUNCATE ... CASCADE
stend db insert '{"table": "orders", "rows": [{"sku": "tea", "quantity": 1, "total": 450}]}'
stend db update '{"table": "orders", "set": {"total": 0}, "where": [{"column": "id", "value": 1}]}'
stend publish -e orders -k order.created -p '{"id": 42}'     # -p @file reads a file
```

They talk to a running stend. The first that applies:

1. the one at `--url` or `STEND_URL`;
2. in a project, the sidecar of its stand, which has to be up, or of its copy with `--name N`;
3. without a manifest, or with `STEND_MANIFEST=0`, the one at `http://localhost:8081`.

`stend mocks load` takes the file from the working directory, not from `dir` of the manifest: with
`dir: e2e`, as `stend init` writes for a new project, it is `e2e/mocks/mocks.yml` in the root.

`insert` and `update` take the [JSON model](API.md#json-model) of the querier without `operation`.

## Modules

Every module has its routes under `/api/<module>` on the API port. [API.md](API.md) describes them,
and so does `/api/docs` on a running stend.

| Module | Routes | On when |
|---|---|---|
| Mock server | `/api/mockserver` | always |
| Hurl runner | `/api/hurl` | always |
| Scenario builder | `/api/scenario` | always |
| Querier: SQL | `/api/querier` | every variable of `postgres.env` is set, in the file or in the environment |
| Publisher | `/api/publisher` | the same for `rabbitmq.env` |
| Consumer | `/api/consumer` | the same for `rabbitmq.env`, and `consumer-config.yml` has at least one consumer |
| WebSocket | `/api/websocket` | `centrifugo.env` is complete |
| Docker | `/api/docker` | `STEND_DOCKER_PROJECT` is set and the Docker socket exists |
| gRPC bridge | `/api/grpc` | `GRPC_TARGET` is set, in `grpc.env` or in the environment |

In a stand the files come from [the manifest](manifest.md#the-sidecar): `stend.postgres`,
`stend.rabbitmq`, `stend.consumers`, `stend.centrifugo`, `stend.docker` and `stend.grpc`. Otherwise
`stend serve` reads them from its working directory, `/opt/stend` in the image. A variable already
set in the environment wins over the same key in a file. A module without its variables is off; one
that has only a part of them is off with a warning in the log. The log names the host that the
querier and the broker modules use.

### Mock server

The mock engine answers HTTP and [gRPC](#grpc-upstreams) on port 8080, which is fixed. Point the
upstream URLs of the service at it: at `http://prices:8080` when `prices` is one of `stend.aliases`,
else at `http://<stend-host>:8080`. Put the mocks every test needs into `mocks/mocks.yml`:

```yaml
- request:
    method: GET
    path: /prices/tea
  response:
    status: 200
    headers: { Content-Type: application/json }
    body: '{"price": 450}'
```

A test adds a mock of its own with `POST /api/mockserver/api/mocks` and checks what the service
sent with `GET /api/mockserver/api/history`; see
[examples/basic](../examples/basic/tests/03.prices/). [Mock format](API.md#53-mock-format) has the
matchers, delays, dynamic responses and the proxy.

A request that no mock matches gets status **666**, so a 666 in the log of the service means a
missing mock; the history shows the request. 601 and 602 are a dynamic response and a proxy that
failed: see [the statuses of the engine](API.md#55-mock-engine-port-8080).

Newer mocks win, and one with `context.times` steps aside once it is used up. So an API that fails
once is:

```hurl
POST http://{{stend_host}}/api/mockserver/api/mocks
{"request": {"method": "GET", "path": "/prices/tea"},
 "response": {"status": 500}, "context": {"times": 1}}
HTTP 200
```

For a connection that is cut or slow put toxiproxy between the service and what it calls, as
[examples/faults](../examples/faults/) does.

- The mocks and the history stay from one test to the next: see
  [how to start with clean ones](tests.md#mocks-and-their-history).
- The mocks file is loaded only when the current session has no mocks. Sessions and their history
  survive restarts.
- Mocks edited in the UI or loaded with `stend mocks load` are written back to that file, so it can
  live in git next to the tests. It keeps its owner, and the mocks that did not change keep their
  place, layout and comments. Mocks added through `/api/mockserver/api/*` stay in memory.
- A file with an error, or with a mock added by hand and not loaded yet, is never written: the edit
  or the load is refused with the reason. So it is after a reset, a test's too, and in a new
  session, which are without the mocks of the file. Load the file, corrected if it has an error:
  press "Reload from file" on the page of the mocks, or run `stend mocks load --reset
  mocks/mocks.yml`. With `--reset` another file replaces the mocks of this one.
- When the file is not loaded whole, "Reload from file" and the save in the mocks.yml tab name the
  line and the reason in place of the tick. The valid mocks are loaded, as at the start of a stand,
  unless the YAML or a matcher is wrong: then none are.

#### gRPC upstreams

The mock engine answers gRPC calls too, on the same port, over HTTP/2 without TLS. Give the service
the address without a scheme: `prices:8080`. A call is matched as the request it is on the wire,
`POST /<package>.<Service>/<Method>`, with its metadata as headers and its message as JSON.

stend needs the types of the messages: a descriptor set, which holds the `.proto` files compiled,
with their imports. It reads every `*.binpb` beside the mocks file, in a stand in `mocks/`, one file
for each upstream. A new set needs no restart. One of these makes it:

```sh
buf build -o e2e/mocks/prices.binpb
protoc --include_imports --descriptor_set_out=e2e/mocks/prices.binpb prices.proto
# without the .proto files: from a server with reflection that serves the service or calls it
grpcurl -plaintext -protoset-out e2e/mocks/prices.binpb localhost:9090 describe prices.v1.Prices
```

The rules are in `mocks/mocks.yml`. The body is the answer message as JSON; the status of an error
is in the headers `grpc-status` and `grpc-message`, and its body is the list of the details:

```yaml
- request:
    path: /prices.v1.Prices/Get
  response:
    body: '{"priceCents": "45000", "currency": "EUR"}'

# Newer mocks win, so the general one comes first.
- request:
    path: /prices.v1.Prices/Get
    body: { sku: unicorn }
  response:
    headers: { grpc-status: NOT_FOUND, grpc-message: no such product }
    body: |
      [{"@type": "type.googleapis.com/google.rpc.BadRequest",
        "fieldViolations": [{"field": "sku", "description": "unknown"}]}]
```

A test adds a mock and checks what the service sent as with HTTP:

```hurl
# A clean history, with the mocks of mocks/mocks.yml.
POST http://{{stend_host}}/api/mockserver/api/reset
HTTP 200

POST http://{{stend_host}}/api/mockserver/mocks/reload
HTTP 200

# The prices service is down for one call.
POST http://{{stend_host}}/api/mockserver/api/mocks
Content-Type: application/json
[{
  "request": {"path": "/prices.v1.Prices/Get", "body": {"sku": "tea"}},
  "response": {"headers": {"grpc-status": "UNAVAILABLE", "grpc-message": "try later"}},
  "context": {"times": 1}
}]
HTTP 200

POST http://{{host}}/orders
{"sku": "tea", "quantity": 3}
HTTP 502

GET http://{{stend_host}}/api/mockserver/api/history
[Query]
path: ^/prices.v1.Prices/Get$
HTTP 200
[Asserts]
jsonpath "$" count == 1
jsonpath "$[0].request.body.quantity" == 3
```

When the mock has no answer (no rule, no types, a body that is not the message) the client gets
`UNIMPLEMENTED` or `INTERNAL` with a message that starts with `stend:` and says what is wrong. Only
unary calls are answered. For a client that insists on TLS put a proxy into the compose file, such
as nginx with `http2 on` and `grpc_pass grpc://stend:8080`. [API.md](API.md#510-grpc-calls) has the
whole mapping.

### Querier

`postgres.env`; the connection does not use TLS:

```sh
DB_HOST=localhost
DB_PORT=5432
DB_USER=postgres
DB_PASS=postgres
DB_NAME=testdb
```

### Publisher and consumer

`rabbitmq.env`, shared by both:

```sh
EVENTSOURCE_HOST=localhost
EVENTSOURCE_PORT=5672
EVENTSOURCE_USER=guest
EVENTSOURCE_PASSWORD=guest
```

The publisher does not declare exchanges: the exchange must exist. `amq.default` is the default
exchange, so the message goes to the queue named by the routing key.

`consumer-config.yml` lists the consumers, with the keys of `stend.consumers`:

```yaml
consumers:
  - name: orders              # key in /api/consumer/*; default "<exchange>:<queue>"
    exchange: orders          # default "exchange"
    exchange_type: topic      # default "direct"
    routing_key: order.#      # default "routing.key"
    queue: stend.orders       # default "queue"
```

Each consumer declares a durable exchange and a durable queue bound with the routing key, keeps
the last 1000 messages in memory and acknowledges all it receives. Give it a queue of its own, so
it does not take the messages of the service's queues.

### WebSocket

`centrifugo.env`, for a client of Centrifugo:

```sh
CENTRIFUGO_WS_URL=ws://localhost:9000/connection/websocket
CENTRIFUGO_TOKEN_SECRET=secret          # HMAC secret of connection tokens
CENTRIFUGO_SUBSCRIPTION_SECRET=secret   # HMAC secret of subscription tokens
```

### Docker

In a stand set `stend.docker: true`. Otherwise set `STEND_DOCKER_PROJECT` to the compose project
name and mount the Docker socket (`STEND_DOCKER_SOCKET`, default `/var/run/docker.sock`). stend
sees only the containers labelled `com.docker.compose.project=<STEND_DOCKER_PROJECT>`.

### gRPC bridge

hurl speaks only HTTP. The bridge takes the request message as JSON, calls the gRPC server of the
service and answers with the outcome as JSON. In a stand:

```yaml
stend:
  grpc: { GRPC_TARGET: "app:9090" }   # a service of the stand and its port, plaintext
```

Otherwise the same keys are in `grpc.env` or in the environment of `stend serve`.

The bridge learns the messages from the server reflection of the service: turn it on in the stand.
For a service without reflection name a descriptor set, a file that holds its `.proto` files
compiled, with their imports:

```yaml
stend:
  grpc: { GRPC_TARGET: "app:9090", GRPC_DESCRIPTORS: mocks/orders.binpb }
```

```sh
buf build -o e2e/mocks/orders.binpb
protoc --include_imports --descriptor_set_out=e2e/mocks/orders.binpb orders.proto
```

Run one of the two by hand, or in `build.run`, which runs in the sources. `GRPC_DESCRIPTORS` is
relative to the [`dir`](manifest.md#grpc) of the manifest, here `e2e`, or to the working directory
of `stend serve`. The file is read at every call, so a new set needs no restart.

A changed value of `stend.grpc`, as of the config of any module, is applied by the next `stend up`,
which recreates the sidecar.

A test calls `POST /api/grpc/<service>/<method>`. The service of these examples, `shop.v1.Orders`,
is made up: no project here serves it.

```hurl
# The body is the request message as JSON. int64 is a string in the answer, as
# the JSON of protobuf has it.
POST http://{{stend_host}}/api/grpc/shop.v1.Orders/Create
x-grpc-meta-authorization: Bearer {{token}}
{"sku": "tea", "quantity": 3}
HTTP 200
[Captures]
id: jsonpath "$.body.id"
[Asserts]
jsonpath "$.code" == "OK"
jsonpath "$.body.totalCents" == "1350"

POST http://{{stend_host}}/api/grpc/shop.v1.Orders/Get
x-grpc-meta-authorization: Bearer {{token}}
{"id": "{{id}}"}
HTTP 200
[Asserts]
jsonpath "$.body.sku" == "tea"
jsonpath "$.body.quantity" == 3
```

```hurl
# A refused call is HTTP 200 too. Here its details name the wrong field.
POST http://{{stend_host}}/api/grpc/shop.v1.Orders/Create
x-grpc-meta-authorization: Bearer {{token}}
{"sku": "tea", "quantity": 0}
HTTP 200
[Asserts]
jsonpath "$.code" == "INVALID_ARGUMENT"
jsonpath "$.details[0]['@type']" endsWith "/google.rpc.BadRequest"
jsonpath "$.details[0].fieldViolations[0].field" == "quantity"
jsonpath "$.body" == null
```

- **200: the call was made.** `code` says how it ended, so assert on it: `HTTP 200` alone also
  passes for `INTERNAL`.
- **502: the call was not made.** There is no gRPC server at `GRPC_TARGET`, or it has no reflection;
  `error` says which. While the service starts, `retry` waits for it.
- 400 is a bad request or a streaming method, 404 a wrong name of the service or the method, 500 a
  bad descriptor set.

The bridge makes unary calls only. Metadata, deadlines, the types and every error are in
[API.md](API.md#9-grpc-apigrpc).

## The UI

```sh
stend open
```

It has the mock server (history, mocks, flow), the querier, the Hurl runner and editor (suites,
cases, live runs, reports), the scenario builder and the API reference. All its assets are in the
binary, so it works offline.

A suite started in the UI gets the `none` and `truncate` [resets](tests.md#resets) of its
`suite.conf`, as in `stend suite`; one file gets the `before` of its suite. The output of the run
says which. A suite that needs `remigrate`, the default without `suite.conf`, or a seed does not
start: the UI cannot apply these, and shows the `stend suite --only` that does.

"On the current data" beside the run buttons ("as is" for all suites) runs without resets, to look
into the data a test left. A single request of a file always runs so.

The Hurl page shows every run live, started in the UI or by `stend suite`. Its report pages serve
the latest run only; earlier ones are in the [history](history.md). The UI writes its report to
`report/` in the container, and `stend suite` to the report of the stand, which the sidecar mounts
read-only at `host-report/`. Without a manifest, mount the `report/` of your project there
yourself.

When `tests/` of the workspace holds suites, the workspace is one service. Otherwise every
subdirectory whose `tests/` holds suites is a service, and the UI lets you pick one.

## stend without a stand

```sh
stend serve --initial-mocks mocks/mocks.yml
```

`stend serve` is what runs in the sidecar. Alone it is a mock server for a frontend or a mobile
client ([examples/mocks-only](../examples/mocks-only/)), or a container beside an environment stend
did not start ([examples/running-env](../examples/running-env/)). It logs JSON on stdout.

Run by hand it listens on 127.0.0.1, ports 8080 (the mocks) and 8081. For a client on another
machine, a phone, or a container, give `--host 0.0.0.0`, which is every address, or one address of
this machine; it has no authentication, so do so only on a network you trust. The image of stend sets
`STEND_HOST=0.0.0.0`, also for a `command:` of yours with other flags. An image of your own that only
copies the binary has to set it too, or nothing outside the container reaches stend.

When the port of the mocks is taken, `stend serve` ends with an error: calls to the mocks would go to
whatever else listens there.

| Flag | Variable | Default | Meaning |
|---|---|---|---|
| `--host` | `STEND_HOST` | `127.0.0.1` | the address to listen on, for both ports |
| `--port` | `STEND_PORT` | `8081` | the API and the UI |
| `--allow-host` | `STEND_ALLOW_HOST` | none | a host name the API and the UI answer to as well, see [below](#host-names); repeat the flag, or separate names by commas in the variable |
| `--log-level` | `STEND_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `--workspace` | `STEND_WORKSPACE` | working directory | the root of the tests of the UI |
| `--mocks-dir` | `STEND_MOCKS_DIR` | `sessions` | where mock sessions are kept |
| `--initial-mocks` | `STEND_INITIAL_MOCKS` | none | a YAML file of mocks loaded at startup |

For a Service named `stend` Kubernetes sets `STEND_PORT=tcp://…` in the pods of its namespace: stend
does not use such a value, and warns of it.

### Host names

The API and the UI answer to `localhost`, to an address, to a name without a dot, as `stend` in a
stand, and to names under `.localhost`, `.local`, `.internal`, `.test` and `.svc`. A request to any
other name gets a 421: a site could point its name at your machine, and its page would then use stend
as one of its own. To open stend under a name of yours, as that of an ingress, allow it:

```sh
STEND_ALLOW_HOST=stend.example.com stend serve
```

The port of the mocks answers to any name.

### Variables and editing

`HURL_VAR_<name>` is passed as `--variable <name>=<value>` to the runs started in the UI, on top of
`vars.env`. To edit tests in the UI of a `stend serve` on this machine, have `hurlfmt` on `PATH`: it
checks and formats them.
