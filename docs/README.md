# stend documentation

stend runs end-to-end tests of an API service in a stand: the service, its database and broker,
and stend itself, started by docker compose. Tests are [Hurl](https://hurl.dev) files.

| Page | What it covers |
|---|---|
| [manifest.md](manifest.md) | a project, `stend init`, `.stend/stend.yaml` key by key, sources, build, ports |
| [stands.md](stands.md) | requirements, what is real and what is stubbed, `up`, `down`, `ps`, `logs`, `exec`, named copies |
| [tests.md](tests.md) | suites, resets, the matrix, variables, waiting for results, parallel runs |
| [cases.md](cases.md) | test cases shown in the UI, scenarios in YAML compiled to Hurl |
| [sidecar.md](sidecar.md) | HTTP and gRPC mocks, SQL, broker, websocket, Docker, the gRPC bridge; `stend mocks`, `db`, `publish`; the UI; `stend serve` |
| [reports.md](reports.md) | the HTML report, `junit.xml`, coverage of the service |
| [history.md](history.md) | the history of runs, `stend runs`, `stend server`, the proxy |
| [commands.md](commands.md) | every command with its flags, environment variables, exit codes, output for scripts |
| [API.md](API.md) | the HTTP API of the sidecar and of `stend server` |
| [../examples/](../examples/) | small projects that run as they are |

stend has no authentication, runs any SQL and can exec into containers. It is a tool for local
runs and CI: never expose it to an untrusted network.

For contributors: [development.md](development.md), [ROADMAP.md](../ROADMAP.md), the
[design](design/server.md) of the stands and the server. Bugs and ideas go to
[issues](https://github.com/assanoff/stend/issues), vulnerabilities the way
[SECURITY.md](../SECURITY.md) says.
