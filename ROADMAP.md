# Roadmap

What stend is, what it has, what comes next and what it will not do. A living plan, not a schedule.

## Vision

stend tests a service. It answers one question: does the service behave correctly. It brings a stand
up, runs Hurl files in it, lets the tests control what surrounds the service, and shows the result.

- **A testing tool, not a platform.** Anything about speed, deployment or scheduling is the job of
  other tools; stend only has to be able to stand beside them. A feature that is not testing is not
  built, and one that got in is removed. A platform that schedules runs, if one is ever needed, will
  be a project of its own.
- **One execution engine.** Tests are Hurl files, and every higher-level format (scenarios) compiles
  to `.hurl` and runs through the same runner, on a laptop as in CI.
- **File-first.** Tests, mocks, seeds, scenarios, suite configs and variables are text files in the
  project's repository. The UI edits those files; there is no hidden state.
- **Single offline binary.** Server-rendered UI (templ + htmx), all assets embedded, no frontend
  build and no CDN.
- **Composable.** Each capability (mocks, database, broker, websocket, runner) is a module of the
  sidecar with its API routes and UI pages; a new one is added without changes to the core.

## What exists today

- **Stands.** `.stend/stend.yaml` describes the stand of a project. `stend up` builds the service on
  the host and starts its compose files with a generated sidecar, on ephemeral ports of `127.0.0.1`:
  stands of different projects, and named copies of one, run side by side.
- **Runs.** `stend test` brings the stand up and runs every suite with its resets, seeds and matrix.
  `--only` runs a part of them, `--vars` takes other variables, `--parallel N` spreads the suites
  over copies of the stand. `stend suite --url` tests an environment stend did not start.
- **What surrounds the service.** HTTP mocks with the history of requests, SQL over HTTP, a RabbitMQ
  publisher and consumer, a websocket client, Docker exec, logs, stop and start.
- **Results.** The exit code, an HTML report, `report.json` and `junit.xml`, one of each for a
  parallel run too, and the coverage of a service built with `go build -cover`.
- **The UI of a stand.** Running files and suites live, step by step too, test cases, the mocks and
  their history, a query builder, the API reference.
- **The history.** Every `stend suite` and `stend test` is recorded in `~/.stend/`. `stend runs`
  prints the runs; `stend server` shows them live in a browser, with the UI of each stand at
  `<project>.localhost`. It only shows: it has no queue and no agent, and starts no runs.
- **Documentation.** [docs/](docs/README.md) for every subject, [examples/](examples/README.md) that
  run as they are.

## Next, in this order

1. **Resets and seeds for runs from the UI of a stand**, as `stend suite` does them.
2. **The gRPC bridge**: hurl tests of gRPC services; the sidecar turns JSON into gRPC calls
   ([plan](docs/plans/20261227-grpc-bridge.md)).
3. **Kubernetes as an environment** the tests run in, also on this machine with kind. stend deploys
   nothing: the project deploys itself, and the sidecar of stend runs beside the service. A design
   comes first, checked on a real cluster.
4. **gRPC mocks** for services with gRPC upstreams, in the style of
   [groxy](https://github.com/semior001/groxy): no `.proto` files, rules that match the method,
   metadata and body. Unary calls first.
5. **The first public release**: the final name (`stend` is a working one), a public repository with
   a clean history, the image for amd64 and arm64 and `go install` checked from the release.
6. **[The backlog](docs/backlog/)**, and small items: the `QUERY` method in the metrics and traces of
   skit, which label it `_OTHER`; `http.MethodQuery` with Go 1.28; an OpenAPI document next to
   `/api/docs`; `truncate` without `CASCADE`, if a suite needs it.

Frozen, kept as they are and not developed without a concrete need: the scenario builder and the
test editors of the UI.

## Not doing

| Idea | Why not |
|---|---|
| Load testing: `stend load`, k6, hurl's `--repeat` and `--jobs` | it asks how fast, not whether correct; a load tool can use the same stand |
| Several replicas of the service | how it scales is a question of its deployment |
| A Kubernetes driver, BuildKit builds, a helm chart | that is deploying: the project deploys itself |
| A queue of runs and an agent: `rerun`, `cancel`, `env hold` | that is scheduling: built, and removed after v0.7; CI starts runs |
| A shared server: separate agents, Postgres, S3, authentication, checks of merge requests, `stend submit` | that is a platform; a CI job runs `stend test --report` and keeps the report |
| A warm pool of stands | `stend test` leaves the stand up for the next run |
| Reruns of failed suites | a pass on the second try hides a failure; `--only` repeats a suite by hand |
| Typed scenario steps | Hurl is the language of the tests, and the scenario builder is frozen |
| A client for `.http` files | it sends requests, it does not test |
| Variable overlays per variant | `[matrix]` and `--vars` do for the suites there are; back when a real one needs it |
