# stend

`stend` is a single-binary companion for end-to-end testing of API services. You run it next to
the service under test (usually in the same docker-compose stack), and your tests use it to
control and observe everything around the service:

- **Mock server** for the service's outbound HTTP dependencies, with request history and
  verification.
- **Querier**: SQL over HTTP against the service's PostgreSQL database, to seed, reset and
  assert state.
- **RabbitMQ** publisher (inject events) and consumer (capture events the service emits).
- **Centrifugo** websocket client (subscribe as a user and capture what is pushed).
- **Docker**: run a command in a container of the stack, such as a cron task that has no HTTP
  endpoint; read a service's log; stop and start a service to test how the rest copes without it.
- **Hurl runner and editor** in the browser, a **scenario builder**, and HTML reports.
- A **CLI** for the same operations from a terminal or CI, plus **code coverage** reports for
  the service under test.

Tests are plain [Hurl](https://hurl.dev) files; stend runs the `hurl` binary, it does not
replace it.

Use stend when you test a service as a black box over HTTP and need its database, broker and
upstream APIs under the test's control. It is a local and CI tool: it has no authentication,
runs arbitrary SQL and can exec into containers. **Never expose it to an untrusted network.**

## How it fits

```
              hurl tests (tests/NN.name/*.hurl)
                |                          |
                v                          v
   service under test  ---------->  stend :8080   mock engine (outbound HTTP)
   (orders-api)                     stend :8081   API + UI: /api/querier, /api/publisher,
                |                          |      /api/consumer, /api/mockserver, ...
                v                          |
   PostgreSQL, RabbitMQ, Centrifugo  <-----+
```

Point the service's upstream URLs at `http://<stend-host>:8080`. Tests talk to the service
directly and to stend on port `8081`.

## Install

Requirements:

- Go 1.27+ to install or build from source.
- `hurl` (with `hurlfmt`, shipped with it) on `PATH` to run suites from the host: `stend run`,
  `stend suite`, `stend scenario run` and the browser runner. The Docker image already contains
  hurl 8.0.1.
- PostgreSQL, RabbitMQ and Centrifugo only for the modules that use them.
- `make` if your suites use the `remigrate` reset or app-env matrices (see
  [Test suites](#test-suites)); `go` for `stend coverage report`.

```sh
go install github.com/assanoff/stend/cmd/stend@latest
```

Docker image (working directory `/opt/stend`, exposes `8080` and `8081`, runs `./stend serve`):

```sh
docker pull ghcr.io/assanoff/stend
```

From source:

```sh
make build                          # templ generate + go build -> build/stend
make build-docker VERSION=v0.1.0    # image ghcr.io/assanoff/stend:v0.1.0
```

## Quick start

### Local binary

```sh
cp postgres.env.example postgres.env       # optional: enables the querier (needs PostgreSQL)
stend serve --log-level=debug
```

Open `http://localhost:8081` (redirects to the mock server UI) and `http://localhost:8081/api/docs`
(API reference built from the enabled modules). Check what is enabled:

```sh
curl http://localhost:8081/api/plugins
curl http://localhost:8081/api/health
```

### Bundled docker compose

`docker-compose.yml` in this repository starts PostgreSQL (5432), RabbitMQ (5672, management UI on
15672, `guest`/`guest`), Centrifugo (9000) and stend built from the local Dockerfile. stend's API
is published on host port `8081`, its mock engine on host port `8080`. All modules are enabled:
the `*.example` config files are mounted as is, and the compose file overrides their `localhost`
hosts with the service names (`DB_HOST=postgres`, `EVENTSOURCE_HOST=rabbitmq`,
`CENTRIFUGO_WS_URL=ws://centrifugo:9000/connection/websocket`); a variable already set in the
environment wins over the same key in a config file.

```sh
docker compose up -d
docker compose logs -f stend
```

### In your project's stack

```yaml
services:
  orders-api:
    environment:
      PAYMENTS_URL: http://stend:8080        # upstream dependency -> stend mock engine
  stend:
    image: ghcr.io/assanoff/stend
    ports: ["8081:8081"]
    environment:
      HURL_VAR_host: orders-api:8080         # hurl variables for runs started from the UI
      HURL_VAR_stend_host: localhost:8081
    volumes:
      - ./tests:/opt/stend/tests
      - ./postgres.env:/opt/stend/postgres.env:ro
      - ./rabbitmq.env:/opt/stend/rabbitmq.env:ro
      - ./consumer-config.yml:/opt/stend/consumer-config.yml:ro
```

### A first test

Variables live next to the suite, in `tests/01.orders/vars.env`:

```
host=localhost:8080
stend_host=localhost:8081
```

`tests/01.orders/01.create.hurl`:

````hurl
# Reset the tables the suite touches.
POST http://{{stend_host}}/api/querier
{"operation": "truncate", "tables": ["orders", "order_items"], "restart_identity": true}
HTTP 200

# Mock the payment provider the service calls.
POST http://{{stend_host}}/api/mockserver/api/mocks
{
  "request": {"method": "POST", "path": "/v1/payments"},
  "response": {"status": 201, "headers": {"Content-Type": "application/json"},
               "body": "{\"payment_id\": \"pay-1\"}"},
  "context": {"times": 1}
}
HTTP 200

POST http://{{host}}/v1/orders
{"customer_id": 42, "items": [{"sku": "A-1", "qty": 2}]}
HTTP 201
[Captures]
order_id: jsonpath "$.id"

# The order is in the database.
QUERY http://{{stend_host}}/api/querier
```
SELECT status FROM orders WHERE id = {{order_id}}
```
HTTP 200
[Asserts]
jsonpath "$[0].status" == "paid"

# The service called the payment provider exactly once.
GET http://{{stend_host}}/api/mockserver/api/history
[QueryStringParams]
path: ^/v1/payments$
HTTP 200
[Asserts]
jsonpath "$" count == 1
````

Run it:

```sh
stend run 01.orders
```

## Modules

Every module mounts its routes under `/api/<module>` on the API port. Module config files are
read from the working directory of `stend serve` (`/opt/stend` in the image). A missing file
disables the module; an incomplete one disables it with a warning in the log. Variables already
set in the environment take precedence over values in these files.

| Module | Routes | Enabled when |
|---|---|---|
| Mock server | `/api/mockserver`, engine on `:8080` | always |
| Hurl runner (UI) | `/api/hurl` | always |
| Scenario builder (UI) | `/api/scenario` | always |
| Querier | `/api/querier` | `postgres.env` is present and complete |
| Publisher | `/api/publisher` | `rabbitmq.env` is present and complete |
| Consumer | `/api/consumer` | `rabbitmq.env` plus `consumer-config.yml` with at least one consumer |
| WebSocket | `/api/websocket` | `centrifugo.env` is present and complete |
| Docker | `/api/docker` | `STEND_DOCKER_PROJECT` is set and the Docker socket exists |

`postgres.env` (the connection does not use TLS):

```
DB_HOST=localhost
DB_PORT=5432
DB_USER=postgres
DB_PASS=postgres
DB_NAME=testdb
```

`rabbitmq.env` (shared by the publisher and the consumer):

```
EVENTSOURCE_HOST=localhost
EVENTSOURCE_PORT=5672
EVENTSOURCE_USER=guest
EVENTSOURCE_PASSWORD=guest
```

The publisher does not declare exchanges; the exchange must already exist. `amq.default` means
the default exchange (the message goes to the queue named by the routing key).

`consumer-config.yml`:

```yaml
consumers:
  - name: orders              # key used by /api/consumer/*; default "<exchange>:<queue>"
    exchange: orders          # default "exchange"
    exchange_type: topic      # default "direct"
    routing_key: order.#      # default "routing.key"
    queue: stend.orders       # default "queue"
```

Each consumer declares a durable exchange and a durable queue bound with the routing key, keeps
the last 1000 messages in memory and acknowledges everything it receives. Give it its own queue,
so it does not take messages from your service's queues.

`centrifugo.env`:

```
CENTRIFUGO_WS_URL=ws://localhost:9000/connection/websocket
CENTRIFUGO_TOKEN_SECRET=secret          # HMAC secret for connection tokens
CENTRIFUGO_SUBSCRIPTION_SECRET=secret   # HMAC secret for subscription tokens
```

Docker module: set `STEND_DOCKER_PROJECT` to the compose project name and mount the Docker
socket (`STEND_DOCKER_SOCKET`, default `/var/run/docker.sock`). stend only sees containers labelled
`com.docker.compose.project=<STEND_DOCKER_PROJECT>`.

## `stend serve`

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `--port` | `STEND_PORT` | `8081` | API and UI port |
| `--log-level` | `STEND_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `--workspace` | `STEND_WORKSPACE` | working directory | root of the test bundles for the Hurl runner and scenario builder |
| `--mocks-dir` | `STEND_MOCKS_DIR` | `sessions` | where mock sessions and history are persisted |
| `--initial-mocks` | `STEND_INITIAL_MOCKS` | none | YAML mocks file loaded at startup |

Environment only:

| Variable | Meaning |
|---|---|
| `STEND_DOCKER_PROJECT` | enables the Docker module for this compose project |
| `STEND_DOCKER_SOCKET` | Docker socket path, default `/var/run/docker.sock` |
| `HURL_VAR_<name>` | passed as `--variable <name>=<value>` to runs started from the UI, on top of `vars.env` |

Notes:

- Precedence: flag, then environment, then a `.env` file in the working directory (loaded by
  every command), then the default.
- The mock engine always listens on port `8080`.
- Sessions in the mocks directory survive restarts. `STEND_INITIAL_MOCKS` is loaded only when the
  current session has no mocks. Mock edits made in the UI are written back to that file, so it
  can live in git next to the tests; mocks added through `/api/mockserver/api/*` stay in memory.

## Test suites

stend discovers suites the same way in the CLI and in the UI:

```
orders-api/                 # project (service) directory
  tests/
    suite.list              # optional: suites to run, in order, one per line (# comments)
    .suiteignore            # optional: suite names to skip (ignored when suite.list exists)
    01.orders/
      vars.env              # hurl --variables-file for every file of the suite
      suite.conf            # optional: reset strategy, matrix
      doc.md                # optional: free-form suite description shown in the UI
      suite.json            # optional: the suite case (see below)
      01.create.hurl        # files run one by one, in name order
      01.create.json        # optional: the test case of 01.create.hurl (see below)
      02.cancel.hurl
    02.payments/
      ...
  scenarios/
    checkout.scenario.yaml  # scenario bundles (see below)
  Makefile                  # targets used by remigrate and app-env (see below)
  report/                   # HTML/JSON reports written by --report and the UI
```

A suite is any directory under `tests/` that contains `*.hurl` files; the `NN.` prefix only fixes
the order. Each file runs as `hurl --test --jobs 1 <file> --variables-file vars.env` (the
variables file only when it exists).
`stend_host` in `vars.env` is a convention for the address of stend's API; stend does not set it.

A test can have a **test case**: `<name>.json` beside `<name>.hurl`, saying what the test checks
in words a reader who has never seen the API can follow. The hurl file is how; the case is what.
A suite can have one too, `suite.json` in its directory (so no test can be named `suite.hurl`):
the same four fields one level up, the suite being a feature and its tests its scenarios. Runs
never read either. The UI shows a test's case over its requests; picking a suite (or its book
button) opens its **overview** on the right: the suite case, then each test with its case folded,
so the suite reads from the feature down to the steps of each scenario. Both are written from the
UI (Describe, the pencil); the navigation and the suite panel mark what has a case and count it.
The `e2e-writer` agent of the feature workflow writes a case with every test.

```json
{
  "name": "category-survey-visible-by-city-and-brand",
  "context": "A survey exists for Almaty and the Acme brand.\nOnly a shopper of both sees it.",
  "steps": [
    "A shopper in Almaty opens the surveys in the Acme app. The survey is in the list.",
    "The same shopper switches to Astana. The survey is not in the list."
  ],
  "proof": "* On success\n** The survey is seen only where city and brand match\n* If unsuccessful\n** The survey is seen in another city"
}
```

- `steps` are what a user or another service does and what they see then, in domain words: no
  paths, methods, status codes or table names. Each step is an action and its result.
- `context` is what exists before the steps and the rules that matter; Markdown, its line breaks
  kept.
- `proof` says what shows success and what shows failure: `*` lines, `**` under them. The UI
  marks the `* On success` line green and the `* If unsuccessful` line red.
- In a suite case, `context` says what the feature is for, its rules and what all its tests
  share; `steps` are its scenarios, about one per test in their order; `proof` says what shows
  the feature works.
- `name` defaults to the file (directory) name without its number; the case is written in the
  language of the spec it comes from, English otherwise.

`suite.conf`:

```ini
before  = truncate:orders,order_items   # reset before the suite (default: remigrate)
between = none                          # reset between files of the suite (default: none)
env     = FEATURE_X                     # matrix keys that are environment of the service

[matrix]
locale    = en, de                      # cartesian product -> one pass per combination
FEATURE_X = off, on
```

Reset strategies for `before` and `between`:

| Strategy | Effect |
|---|---|
| `none` | nothing |
| `truncate:t1,t2` | `TRUNCATE t1, t2 CASCADE` through stend's querier |
| `truncate-restart:t1,t2` | the same plus `RESTART IDENTITY` |
| `remigrate` | runs `make -C <project dir> remigrate`; your Makefile must provide the target |

Without `suite.conf` a suite uses `before = remigrate`. An unknown strategy falls back to
`remigrate` with a warning.

Matrix: every combination (at most 64; the rest are dropped with a warning) runs the suite once,
with the values passed as `--variable` on top of `vars.env`. Keys listed in `env` are not hurl
variables: before such a variant `stend suite` runs
`make -C <project dir> app-env-set ENV="FEATURE_X=on"` (your target recreates the service with that
environment) and `make -C <project dir> app-env-reset` after the suite. The UI runner skips
app-env keys with a warning.

Workspace: if `<workspace>/tests` contains suites, the workspace is a single service. Otherwise
every direct subdirectory whose `tests/` contains suites is a service, and the UI lets you pick
one.

Scenarios (`<service>/scenarios/*.scenario.yaml`) chain existing tests and inline Hurl into one
`.hurl`, so captures flow from step to step:

```yaml
name: checkout
description: Create an order and pay for it
vars:
  host: localhost:8080
  stend_host: localhost:8081
steps:
  - name: create order
    ref: tests/01.orders/01.create.hurl    # relative to the service directory
  - name: pay
    hurl: |
      POST http://{{host}}/v1/orders/{{order_id}}/pay
      HTTP 200
```

## CLI

Client commands (`mocks`, `db`, `publish`, and `suite` for its truncate resets and its live
progress) talk to a running stend at `--url`, `STEND_URL` or the default `http://localhost:8081`.
Every command exits non-zero on failure.

| Command | What it does |
|---|---|
| `stend serve` | start the server (see above) |
| `stend run <suite\|dir\|file.hurl>` | run one suite or file on the current state, no resets; expands the suite matrix. `-v` verbose, `-r` report in `report/`, `--vars FILE` (repeatable, later wins; replaces the default `vars.env`) |
| `stend suite` | run every suite of the project in the current directory with resets, matrix and app env; prints `SUITE: passed=N failed=M`; the Hurl page of the stend shows the run live. Ctrl-C stops the run. `-v`, `-r`, `--url` |
| `stend mocks list` | print the current session's mocks |
| `stend mocks load [--reset] <file>` | add mocks from a YAML or JSON (`.json`) file |
| `stend mocks reset [--force]` | reset sessions; `--force` also drops locked mocks |
| `stend db query "<sql>"` | read-only SQL, prints rows as JSON |
| `stend db exec "<sql>"` | mutating SQL, prints `rows_affected` |
| `stend db truncate t1,t2 [--restart-identity]` | truncate tables (`CASCADE`) |
| `stend db insert '<json>'`, `stend db update '<json>'` | structured insert/update (the querier model without `operation`) |
| `stend publish -e <exchange> -k <routing key> -p <json\|@file>` | publish a message |
| `stend scenario compile <file> [--out f] [--vars-out f]` | compile a scenario to `.hurl` (and `vars.env`) |
| `stend scenario run [-v] <file>` | compile and run a scenario |
| `stend scenario import <file.hurl> [--out f]` | make a one-step scenario from a `.hurl` file |
| `stend report open` | open `report/index.html` |
| `stend coverage report --src <dir>` | build a coverage report (see below) |
| `stend coverage open` | open `report/coverage/index.html` |
| `stend version` | print the version |

`stend mocks load` uses the UI endpoint, so with `STEND_INITIAL_MOCKS` set the loaded mocks are
also written to that file.

Examples:

```sh
export STEND_URL=http://localhost:8081   # only needed for a non-default address
stend db query "SELECT id, status FROM orders ORDER BY id DESC LIMIT 5"
stend db update '{"table":"orders","set":{"status":"paid"},"where":[{"column":"id","op":"eq","value":42}]}'
stend publish -e orders -k order.created -p '{"id": 42}'
stend run tests/01.orders/02.cancel.hurl -v
stend suite --report && stend report open
```

## UI

| Page | Path |
|---|---|
| Mock server: history, mocks (form and raw YAML editor), flow visualization | `/api/mockserver/history` |
| Querier: build and run queries | `/api/querier` |
| Hurl runner and editor: suites, live run log, step-by-step runs, configs, reports | `/api/hurl` |
| Scenario builder | `/api/scenario` |
| API reference | `/api/docs` |
| Report and coverage of the latest run, from the UI or on the host (the navbar links Report and Coverage) | `/api/hurl/report/`, `/api/hurl/report/coverage/` |

The report pages serve the latest run: the UI writes its report to `report/` in the
container, and a run on the host (`stend suite --report`) is seen when the project mounts its
`report/` read-only at `host-report/` (the newer `index.html` wins).

The Hurl page has three columns: every suite of every service as a flat list on the left, the
panel of the selected suite with its files in the middle, the view or run of a file on the right.
Picking a suite or a file puts its link in the address bar
(`/api/hurl?service=<name>&suite=<suite>&file=<file.hurl>`), so a reload, the back button or a
shared link opens the same suite and file. Each of the two left columns folds into a narrow rail
with its panel-left button, giving its room to the file panel (a click on the rail unfolds it; the
browser keeps what was folded, and picking a suite unfolds its panel). `/` focuses the suite
filter. A suite row keeps its
reset strategy and matrix short (`truncate-restart ×7 · each file`, `matrix ×6`; the whole of
them in the tooltip and in the suite panel).

The page shows every run live, whether it is started in the UI or by `stend suite` on the host:
the navigation header counts the test files left in the runs that go (`12 left · 1 running ·
11 queued`), a suite row shows its files (`2/5` while they run, then `5/5` passed) and how long
ago it last ran, and the service shows the run status (`12/40`, then `39/40 · 1m23s`). The
suite panel shows the suite as a badge (queued, running, passed, failed) with its passed, failed
and left files; in its list of files the queued ones wait, the running one spins and a finished
one shows its time and asserts (`65/65`). A test run started in the
UI goes on to its end when you open another file or close the page, as `stend suite` does; a
run as plain HTTP stops with its page. The log of a run streams with htmx (`hx-get` of the run
view, `hx-sse.js`). `stend suite` posts each step to
`POST /api/hurl/progress` (paths relative to the project; the stend takes the service of that
name or its only service); a stend that is down or older only gets one warning, and the run goes
on. The page follows `GET /api/hurl/live` (htmx `hx-sse:connect`), which sends the state of every
file first and then each change as out-of-band swaps; it reconnects on its own after a restart of
the stend. `stend run` does not report its runs.

The UI is server-rendered and all assets are embedded in the binary; it works offline.

## Code coverage

stend can show which code of the service the e2e tests exercised:

1. Build the service with `go build -cover` and run it with `GOCOVERDIR` pointing at a
   directory (stend reads `report/coverage/data` by default).
2. Run the tests, then stop the service gracefully: Go writes the counters when the process
   exits.
3. Build the report, passing the service's module root:

```sh
stend coverage report --src ../orders-api [--data report/coverage/data] [--out report/coverage]
stend coverage open
```

The report is a per-file index with percentages plus Go's own `coverage-go.html`. The UI runner
keeps `report/coverage` between runs and links it next to the Hurl report.

## HTTP API

See [docs/API.md](docs/API.md), or `/api/docs` on a running server.

## Development

```sh
make dev              # templ generate + go run ./cmd/stend serve --log-level=debug
make build            # build/stend
make test             # go test -race ./internal/... ./cmd/...
make lint             # golangci-lint
make generate-templ   # regenerate *_templ.go after editing .templ files
```

### Releasing

A release is a `vX.Y.Z` tag: it runs `.github/workflows/release.yml`, which publishes
`ghcr.io/assanoff/stend:X.Y.Z` (and `X.Y`, `latest`) for amd64 and arm64. The binary needs no
release step: `go install github.com/assanoff/stend/cmd/stend@vX.Y.Z`. Commit and push to `master`
first, then:

```sh
make version          # the latest release
make changes          # the commits since it
make release-suggest  # the version they call for: feat: -> minor, ! or BREAKING CHANGE -> major
                      # (minor below v1), anything else -> patch
make release-auto     # tag and push that version
make release VERSION=v0.2.0             # or pick it: one patch, minor or major step up
make release-patch | release-minor | release-major
```

Before it tags, `scripts/release.sh` refuses a dirty tree, a commit that is not on
`origin/master` (`BRANCH=` for another branch), a version that is not one step above the latest tag
and a release with no commits since it (`FORCE=1` to release anyway), then runs what CI checks:
the generated templ code is up to date, `go vet`, `go test -race`, golangci-lint. The checks run
alone as `make check-clean`, `check-pushed`, `check-version`, `check-changes`.

## License

MIT, see [LICENSE](LICENSE).
# stend
