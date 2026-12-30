# stend

**One binary for end-to-end tests of an API service.** All it needs is Docker.

stend starts a stand by docker compose (the service, its database and broker, and stend itself
beside them), runs [Hurl](https://hurl.dev) files in it and shows the run in its UI. The command, the
mock server, the UI and the reports are the same binary, with nothing else to set up. Inside the
stand the tests control what surrounds the service:

- a **mock server** for its outbound HTTP and gRPC calls, with the history of requests;
- **SQL over HTTP** against its PostgreSQL, to seed, reset and check state;
- a **RabbitMQ** publisher and consumer, a websocket client, Docker exec and logs;
- **reports**: HTML, `junit.xml`, coverage of the service, and a history of runs.

A test can say in plain words what it checks: a [test case](docs/cases.md) beside it holds the
context, the steps, and what proves success or failure. The UI of the stand puts the cases, the
requests and the live run in one place, so it shows what the application has to do and whether it
does:

![The UI of a stand during a run: the suites with their live results on the left, the tests of a suite with one failure in the middle, and the test case of that test with its steps, proof and requests on the right](docs/images/ui.png)

*A run of [skit-x](https://github.com/assanoff/skit-x). The limit of an import was broken for the
picture, and the test of the limit is red.*

stend has no authentication, runs any SQL and can exec into containers. It is a tool for local
runs and CI: **never expose it to an untrusted network.**

## Install

```sh
go install github.com/assanoff/stend/cmd/stend@latest
```

Without Go, take the archive of the [latest release](https://github.com/assanoff/stend/releases/latest)
for Linux or macOS, `amd64` or `arm64`:

```sh
mkdir -p ~/.local/bin   # or another directory on PATH
curl -fsSL https://github.com/assanoff/stend/releases/latest/download/stend_linux_amd64.tar.gz |
  tar xz -C ~/.local/bin stend
```

stend needs Docker with compose 2.24 or later, and `go install` needs Go 1.27 or later. The tests
run inside the stand, in the image `ghcr.io/assanoff/stend`, which has hurl. A stand takes the image
of the same version as the binary, and Docker pulls it on the first run
([more about the image](docs/stands.md#the-image-of-the-sidecar)).

The mock server alone needs no install, `docker run` is enough: see
[examples/mocks-only](examples/mocks-only/).

## Quick start

In the repository of a service that has a compose file:

```sh
stend init       # writes .stend/stend.yaml and a smoke test
stend test       # builds the service, starts the stand, runs every suite
stend down -v    # removes the stand
```

`stend test` again rebuilds only what changed. `--report` adds the reports, `--parallel 4` runs
the suites on four copies of the stand. `stend check` lists what the manifest still lacks.

A test mocks the external API, calls the service and checks the database, here of the service in
[examples/app](examples/app/):

````hurl
POST http://{{stend_host}}/api/mockserver/api/mocks
{"request": {"method": "GET", "path": "/prices/tea"},
 "response": {"status": 200, "body": "{\"price\": 450}"}}
HTTP 200

POST http://{{host}}/orders
{"sku": "tea", "quantity": 3}
HTTP 201
[Asserts]
jsonpath "$.total" == 1350

QUERY http://{{stend_host}}/api/querier
```
SELECT sku, total FROM orders
```
HTTP 200
[Asserts]
jsonpath "$[0].total" == 1350
````

To run it, save it beside the smoke suite of `stend init` as `02.orders/01.create.hurl`, with a
`02.orders/suite.conf` that says `before = truncate:orders`. Then add a key, which `stend init`
does not write, to `.stend/stend.yaml`, and run `stend test`:

```yaml
stend:
  aliases: [prices]   # the mock server answers as http://prices:8080
```

## Coverage

For a Go service with the key `coverage` in its manifest, `stend test --report` also shows
[which code the tests have run](docs/reports.md#coverage): by package, by file and by line. Here the
tests change the price of a product, but none renames one, and none updates or deletes a product
that does not exist:

![The coverage of a Go file: the lines that the tests have run are green, the branches they never reached are red](docs/images/coverage.png)

## Where to go next

- [examples/](examples/): small projects that run as they are. Start with `basic`.
- [docs/](docs/): the manifest, stands, tests, the sidecar, reports, the history, every command.
- [docs/API.md](docs/API.md): the HTTP API; `/api/docs` on a running stend shows its own.
- [skit-x](https://github.com/assanoff/skit-x): a complete project tested with stend.
- [docs/development.md](docs/development.md): building and testing stend itself.

## License

MIT, see [LICENSE](LICENSE). The licenses of the files of others that the UI embeds are in
[NOTICE.md](NOTICE.md).
