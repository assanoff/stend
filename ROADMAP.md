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

Stands described by `.stend/stend.yaml`; suites of Hurl files with resets, seeds and a matrix, on
one stand or on parallel copies of it; HTTP and gRPC mocks, SQL, RabbitMQ and a websocket beside the
service; reports, coverage and a history of runs. [docs/](docs/README.md) has every subject, and
[examples/](examples/README.md) run as they are.

## Next

Fixes and small additions: they are in [issues](https://github.com/assanoff/stend/issues), and a
bug that makes a test pass wrongly goes first. One idea waits for somebody who needs it: an OpenAPI
document next to `/api/docs`.

Frozen, kept as they are and not developed without a concrete need: the scenario builder and the
test editors of the UI.

## Not doing

| Idea | Why not |
|---|---|
| Load testing: `stend load`, k6, hurl's `--repeat` and `--jobs` | it asks how fast, not whether correct; a load tool can use the same stand |
| Several replicas of the service | how it scales is a question of its deployment |
| A Kubernetes driver, BuildKit builds, a helm chart | that is deploying: the project deploys itself |
| A manifest for an environment stend did not start | no real suite has asked for seeds or coverage in a cluster; back when one does, as host commands in the manifest |
| A queue of runs and an agent: `rerun`, `cancel`, `env hold` | that is scheduling: built, and removed after v0.7; CI starts runs |
| A shared server: separate agents, Postgres, S3, authentication, checks of merge requests, `stend submit` | that is a platform; a CI job runs `stend test --report` and keeps the report |
| A warm pool of stands | `stend test` leaves the stand up for the next run |
| Reruns of failed suites | a pass on the second try hides a failure; `--only` repeats a suite by hand |
| Typed scenario steps | Hurl is the language of the tests, and the scenario builder is frozen |
| A client for `.http` files | it sends requests, it does not test |
| Variable overlays per variant | `[matrix]` and `--vars` do for the suites there are; back when a real one needs it |
