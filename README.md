# stend

stend is a single-binary companion for end-to-end tests of API services. It starts a stand of
the service under test, with stend inside it, and puts everything around the service under the
tests' control:

- a **mock server** for the service's outbound HTTP calls, with request history and verification;
- **SQL over HTTP** against the service's PostgreSQL, to seed, reset and assert state;
- a **RabbitMQ** publisher and consumer, a **Centrifugo** websocket client, **Docker** exec and logs;
- a **browser UI and a CLI** that run [Hurl](https://hurl.dev) suites, with HTML and coverage
  reports.

Tests are plain Hurl files: stend runs the `hurl` binary, it does not replace it. Stands of
different services, and copies of one, run side by side on one machine.

stend has no authentication, runs any SQL and can exec into containers. It is a tool for local
runs and CI: **never expose it to an untrusted network.**

## Install

```sh
go install github.com/assanoff/stend/cmd/stend@latest
```

stend needs Docker with compose 2.24 or later, and `go install` Go 1.27 or later. The tests run
inside the stand, in the image of stend (`ghcr.io/assanoff/stend`, hurl included). Coverage
reports need Go on the host; without a manifest, and for `stend scenario run`, hurl runs on the
host too (see Requirements in the reference).

## Quick start

In the repository of a service with a compose file:

```sh
stend init              # writes .stend/stend.yaml and a smoke test in e2e/tests/
stend up                # builds the service, starts the stand, prints its addresses
stend suite --report    # runs every suite inside the stand
stend down -v           # removes the stand
```

Day to day, `stend test` (or `stend test <dir>`) is up and suite in one: it rebuilds what
changed, runs every suite and prints where the stand is; `--report` adds the HTML and coverage
reports, and `--parallel 4` spreads the suites over four copies of the stand.

`stend init` prints what it could not find out, and `stend check` lists what is still missing.
A test, `e2e/tests/01.orders/01.create.hurl`, mocks the upstream, calls the service and checks
the database:

````hurl
POST http://{{stend_host}}/api/mockserver/api/mocks
{"request": {"method": "POST", "path": "/v1/payments"}, "response": {"status": 201}}
HTTP 200

POST http://{{host}}/v1/orders
{"customer_id": 42}
HTTP 201
[Captures]
order_id: jsonpath "$.id"

QUERY http://{{stend_host}}/api/querier
```
SELECT status FROM orders WHERE id = {{order_id}}
```
HTTP 200
[Asserts]
jsonpath "$[0].status" == "paid"
````

`host` and `stend_host` are `vars` of `.stend/stend.yaml`, addresses inside the stand: init
writes `host`, such as `app:8080`; add `stend_host: localhost:8081`, the API of stend. The
service calls the mock engine at `http://stend:8080`, or at a name of `stend.aliases`. Before a
suite stend resets the database with the steps of `reset.remigrate`; a `suite.conf` next to the
test with `before = truncate:orders` or `before = none` needs none.

[examples/](examples/) holds small projects that run as they are: a stand and its suites, CI,
faults, a light load check, an environment that already runs, and the mock server alone. A complete
project is [skit-x](https://github.com/assanoff/skit-x): its stand is in `.stend/`, its tests in
`e2e/`.

## History and the server

Every `stend suite` also records its run in `~/.stend/`: its results, and copies of its report
and coverage report when it made them, which the next run does not overwrite. `stend runs list`
and `stend runs show <id>` print them. `stend server --agent` shows the history in a browser at
`http://127.0.0.1:7070/`, a run live as it goes; it repeats and cancels runs from its pages or
from `stend rerun` and `stend cancel`, bringing the stand up when needed, holds the stand of a
failed run for 30 minutes (`stend env hold` holds one by hand), and opens the UI of a stand at
`http://<project>.localhost:7070/`. It listens on the loopback address only and has no
authentication. `stend server` runs in the terminal; `stend server -d` starts it in the
background and returns, with its log in `~/.stend/server.log`. `stend server status`, `stop` and
`restart` reach it from any directory. A CI job without a server sets `STEND_HISTORY=0`.

## Documentation

- [The reference](https://pkg.go.dev/github.com/assanoff/stend/cmd/stend), or `go doc ./cmd/stend`
  in a checkout: projects and the manifest, stands and copies, `stend init`, the commands,
  modules, suites, test cases, scenarios, coverage, the history and `stend server`.
- [docs/API.md](docs/API.md): the HTTP API of stend and of `stend server`; `/api/docs` on a
  running stend shows its own.
- `stend <command> --help`: the flags of a command.

## Development

```sh
make dev              # templ generate, then stend serve from source
make build            # build/stend
make test
make test-docker      # integration tests with real Docker
make lint
make generate-templ   # regenerate *_templ.go after editing .templ files
```

The golden answers (`testdata/golden/`) are rewritten with `-update`, which only the packages
that have them take:

```sh
go test ./internal/core ./internal/cli ./internal/ui/shell \
  $(go list ./internal/plugins/... | grep -v /templates) -update
```

`docker-compose.yml` starts PostgreSQL, RabbitMQ and Centrifugo for a `stend serve` of its own;
copy each `*.env.example` to its `.env` name next to it.

Releases are tags, cut by [rel](https://github.com/assanoff/cmd/tree/master/rel): `rel next`, `rel auto`
(`.rel.yaml` holds what it verifies first).

## License

MIT, see [LICENSE](LICENSE).
