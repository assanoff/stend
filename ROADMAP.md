# Roadmap

A living plan. It describes where stend is heading, not a schedule.

## Vision

stend is an extensible engine for end-to-end testing of API services, shipped as one binary that
is both a browser UI and a CLI with the same operations.

Principles:

- **One execution engine.** Tests are Hurl files and every higher-level format (scenarios, future
  `.http` files) compiles to `.hurl` and runs through the same runner. No second engine.
- **File-first.** Tests, mocks, scenarios, suite configs and variables are text files in the
  project's repository. The UI edits those files; there is no hidden state.
- **Single offline binary.** Server-rendered UI (templ + htmx), all assets embedded, no frontend
  build and no CDN.
- **Composable.** Each capability (mocks, database, broker, websocket, runner) is a module that
  contributes API routes and UI pages; new kinds of testing are added as modules without changes
  to the core.

## What exists today

- HTTP mock server: static, dynamic (Go templates with Sprig and fake-data helpers, Lua) and proxy
  responses, rich matchers, call limits, sessions, request history, verification, flow
  visualization, mocks file edited from the UI.
- Querier: SQL over HTTP with a structured model or raw SQL (`QUERY` for reads, `POST` for
  writes), plus a query builder page.
- RabbitMQ publisher (verbatim payloads, publisher confirms) and consumer (message capture).
- Centrifugo websocket client; Docker exec, logs, stop and start for compose services.
- Hurl runner in the browser: workspace with several services, live progress over SSE, HTML
  report, step-by-step runs, HTTP mode without asserts, structured and plain-text editors,
  editors for `vars.env` and service `.env` files, suite descriptions.
- Suite orchestration: discovery, reset strategies, matrix runs, service environment variants.
- Scenario builder: bundles of referenced and inline Hurl steps compiled into one `.hurl`.
- Stands (phase 1 of [the server design](docs/design/server.md)): a project describes its stand
  in `.stend/stend.yaml`; `stend up` builds the application on the host, starts its compose files
  with ephemeral ports of `127.0.0.1` and a generated stend sidecar, and `stend suite` runs hurl
  inside the stand. Stands of different applications, and named copies of one, run side by side.
- History and the local server (phase 2): every `stend suite` records its run in `~/.stend/`
  (results in SQLite, the report, coverage report and log in `runs/<id>/`); `stend server
  --agent` shows projects, runs and stands live in a browser, queues reruns in the runs table and
  runs them on the stands, holds a stand after a failed run, and proxies the UI of a stand at
  `<project>.localhost`.
- CLI: `init`, `check`, `config`, `up`, `down`, `ps`, `logs`, `exec`, `open`, `prune`, `serve`,
  `test`, `run`, `suite`, `runs`, `rerun`, `cancel`, `env hold`, `project`, `server`, `mocks`, `db`,
  `publish`, `scenario`, `report`, `coverage`, `version`.
- Code coverage reports for the service under test from `go build -cover` binaries.
- API reference page built from the module route metadata.

## Directions

### stend as a server

[docs/design/server.md](docs/design/server.md): many parallel runs, of one application or of
different ones, locally, on a shared server and as checks of merge requests. In phases, each
useful on its own:

- [x] 0: hurl's `retry` in place of fixed sleeps in suites; no change in stend.
- [x] 1: `.stend/`, `stend init`, the compose driver, the generated sidecar, `up`/`down`/`suite`,
  the host build.
- [x] 2: `stend server --agent`: history in `~/.stend/`, a page per run, holding a stand, a proxy.
- [ ] 3: `parallel: N`, a warm pool, reruns of failed suites, test history, coverage trend.
- [ ] 4: a gRPC bridge for hurl tests; independent of 2 and 3.
- [ ] 5: separate agents (`stend agent`, with the Docker socket of the sidecar behind them),
  Postgres, S3, authentication, GitLab/GitHub, `stend submit`.
- [ ] 6: a k8s driver, BuildKit builds, a helm chart.

### First public release

- Choose the final name: `stend` is a working one.
- Make the repository public with a clean history and release `v0.1.0` (`make release-auto`).
- The tag runs the release workflow for the first time: check that `ghcr.io/assanoff/stend` is
  built for amd64 and arm64 and contains `hurl`, and that
  `go install github.com/assanoff/stend/cmd/stend@v0.1.0` works.
- Test environments then pin a release, the image tag and the `go install` version, instead of
  building stend from a checkout.

### Typed scenario steps

Today a scenario step is a reference to a `.hurl` file or inline Hurl. Next is a palette of typed
steps, each with its own form in the UI and compiled to Hurl: `http`, database query and assert,
`truncate`, `insert`/`update`/`exec`, `publish`, consumer assert, websocket connect and assert,
`wait`, mock history assert. Import of `.hurl` into a scenario should recognise calls to stend
endpoints and turn them into typed steps, keeping unknown entries as raw HTTP steps, so that import
and export round-trip.

### Variable overlays and matrices

Hurl variables already resolve as a stack (`vars.env`, extra variable files, matrix values,
`HURL_VAR_*`). Planned:

- per-variant overlays: `tests/<suite>/vars.<variant>.env` or a `[vars]` block in `suite.conf`;
- one-off overrides from the CLI (`stend run <suite> --var K=V`);
- in the UI: editing `[matrix]` in the config editor, a variant selector, and results grouped by
  variant, then by file.

### gRPC mocks

A gRPC counterpart of the HTTP mock server for services with gRPC upstreams, in the style of
[groxy](https://github.com/semior001/groxy): no `.proto` files, responses described with only the
fields that matter, YAML rules matching method, metadata and body, runtime protobuf compilation,
reflection merged from the real upstream. Unary calls first. Open choice: run such a tool as a
sidecar managed by stend, embed it as a library, or build a minimal reflection-based mock.

### Load testing with scenarios

Run an existing scenario as many parallel sessions (virtual users times iterations or duration)
to load a service with realistic flows:

- datasets bound per session (for example a pool of users), isolated captures and variables;
- guidelines for load-safe steps: server-generated unique keys, lookups by name rather than by
  index, idempotent preparation;
- aggregated results (RPS, p95/p99 latency, error rate) streamed live to the UI, and Prometheus
  metrics;
- CLI: `stend load <scenario> --vus N --duration D [--dataset FILE]`.

This requires `Run`, `Runner` and `Results` to be first-class objects that support parallel runs
and datasets, not just a single sequential pass.

### API client for `.http` files

Open and run the `.http` request collections many projects already keep (REST Client dialect:
`###` separators, `@var` file variables, named requests and request chaining, system variables
such as `{{$guid}}`, environments). In the UI: a tree of files and requests, Send for one request
with the full response, Run for a file, editing in place. Execution natively for interactive
sends, or by converting to `.hurl` to get asserts and reports; the same converter feeds scenario
import. Configurable directory (`--http-dir`, default `./.http`) and `stend http run <file>[#req]`.

### Engine extensibility

Formalise the module interface so that a component contributes scenario actions, API routes, UI
pages and, optionally, a run mode. Run modes beyond functional runs: load, chaos (latency and
error injection in mocks), contract and regression checks (recorded snapshots).

### Mock traffic for load and regression runs

Mock history already lists and counts the calls to a path, a call limit (`times`) makes the next
N requests fail, and `delay` adds latency. Missing for load runs and regression checks:

- a per-path call count that a load tool reads cheaply, without the bodies;
- latency and error injection on an existing mock at runtime, for a number of calls or for a
  time, without replacing the mock;
- snapshots of the history and a diff of a run against a saved one (added, removed and changed
  calls).

### HTTP QUERY across the stack

- Metrics and trace span names label `QUERY` requests `_OTHER`: skit's HTTP middleware
  (`middleware.Method`) has to know the method; so do skit's default CORS methods and the request
  body in its curl log.
- With Go 1.28: replace the `"QUERY"` literals with `http.MethodQuery`; Go 1.28 also follows
  redirects and retries `QUERY` as it does other safe methods.

### Smaller items and open questions

- A machine-readable OpenAPI document next to `/api/docs`.
- Optional migrations and seed data in `stend db`.
- A switch for `truncate` without `CASCADE`, if a suite needs it.
