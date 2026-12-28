# stend as a server: design

> **Status, 2026-12-27.** The design of a platform, written on 2026-12-15 and last changed on
> 2026-12-19. stend does not become one: it tests a service, and [ROADMAP.md](../../ROADMAP.md) says
> what is planned now. Below, "phase", "server" and "today" are those of the old plan.
>
> - **Built and in the code:** `.stend/` and its manifest, sources on this machine, stands and the
>   compose driver, the history in `~/.stend/`, `stend server` as a viewer of it, the proxy to the UI
>   of a stand, the security of the local mode, the gRPC bridge (unary calls). `parallel: N` runs
>   over plain copies of the stand, without leases.
> - **Built and removed after v0.7:** the queue, the agent and the holds of stands: `stend server
>   --agent`, `stend rerun`, `stend cancel`, `stend env hold`.
> - **Kubernetes** stays without code of its own: the tests run against a cluster as
>   [examples/kind](../../examples/kind/README.md) shows.
> - **No longer planned:** the warm pool, reruns of failed suites, the console, test history and
>   coverage trend (the rest of phase 3), and phases 5 and 6 whole: separate agents, Postgres, S3,
>   authentication, GitLab and GitHub, `stend submit`, the k8s driver, BuildKit, the helm chart.

## Goal

Today one stand runs at a time: compose files publish fixed host ports, tests run on the host
against `localhost`, orchestration lives in make, and reports exist only while the stand is up.
stend should serve many parallel runs, of one application or of different ones, and work:

1. locally, in one process, as simply as now;
2. as a shared server on a VM or in Kubernetes, with a queue, history and UI;
3. as a thin client in a CI job: `stend submit --wait --junit report.xml`;
4. as an external check of commits and merge requests (GitLab, GitHub).

The model is LUCI / build.golang.org. The difference: our unit of work is not a build but an
ephemeral environment (application, database, broker, stubs), so most of the design is about
isolating and resetting environments.

What runs here are scenario tests of a service: the application, its database and its broker are
real, the neighbouring services are stubs. Strictly these are component tests. stend calls them e2e
in the everyday sense: for one service they go from its API to its database and queues. With the
`k8s` and `static` drivers the same tests can also run against real neighbours.

## Roles of the binary

- **`stend server`**: queue and scheduler, API, UI, history, GitLab/GitHub integration, proxy to the
  UI of an environment. Results in SQLite (local) or Postgres; artifacts on disk or S3.
- **`stend agent`**: registers with capacity and labels, takes tasks by long-poll, builds images,
  creates, resets and destroys environments, runs `exec`/`logs`/`restart` for the sidecar, uploads
  artifacts. The agent opens every connection, so the server never has to reach it.
- **`stend serve`**: the sidecar in each environment, today's stend: mocks, querier, publisher,
  consumer, websocket, hurl runner. hurl runs here, inside the environment's network, so no port
  has to be published.
- **CLI**: a client of the server, or direct local mode without one.

`stend server --agent` runs server and agent in one process; that is the local setup, and in
phase 2 the only one: `stend agent` as a process of its own, which registers with a server, comes
with the shared server in phase 5. The local agent does not long-poll: the queue of the local
setup is the `runs` table of SQLite in `~/.stend/stend.db` (`queued -> running -> done`). The
agent claims the oldest queued run whose stand has no running run and is not held, in one
immediate transaction, and runs it as children of the same binary (`stend up` when the stand is
not up, then `stend suite --run <id> --report`), which record into that row as any
`stend suite` does. `rerun` and `cancel` write the table themselves, so they work while no
server runs. skit's queue, which needs Postgres, takes over with Postgres in phase 5.

Decided: one sidecar per environment, not one multi-tenant stend. Isolation is complete and the
mock engine, querier and consumer need no notion of a tenant.

## Project layout: `.stend/`

A project is a directory with `.stend/stend.yaml`. Where that directory is, and where the
application's sources are, are two separate questions, so tests can live in three places.

**In the application's repository.** Tests and code change in one merge request and share a revision.

```
orders-api/
  .stend/stend.yaml             # dir: e2e, source: .
  e2e/{tests,mocks,scenarios}/
  cmd/  internal/  ...
```

**In one repository for many applications.**

```
e2e/
  .stend/workspace.yaml         # values shared by all projects
  orders-api/.stend/stend.yaml  # source: { git: https://git.example.org/shop/orders-api.git }
  orders-api/{tests,mocks,scenarios}/
```

A push to the application takes the tests branch of the same name if there is one, else the main
branch; `stend submit --tests-rev` names it explicitly.

**On the server.** The layout is one of the two above; the server gets it by
`stend project add <git-url>`, by `stend project add /srv/e2e`, or from the CLI together with the run.
The archive of the tests is kept with every run, so a run can be repeated without git. Tests edited
in the UI are written to the directory; for a git source the UI gives the change as a patch.

`e2e/` is the default because it is visible: search tools and editors skip hidden directories. `dir`
changes it, also to `.stend`.

### Files

| File | In git | Content |
|---|---|---|
| `.stend/stend.yaml` | yes | the manifest |
| `.stend/workspace.yaml` | yes | defaults for all projects below, in the root of a shared repository |
| `.stend/compose.yml`, `.stend/Dockerfile` | yes | only when the project has none of its own |
| `.stend/local.yaml` | no | any manifest key, changed for this checkout only |
| `.stend/state/` | no | stands that are up and the latest report |

- Paths in these files are relative to the project directory, the one that contains `.stend/`.
- Later wins: `workspace.yaml`, `stend.yaml`, `local.yaml`. Maps merge by key, lists are replaced.
- Commands look for `.stend/stend.yaml` upwards from the working directory; `-C <dir>` names the
  project. They look for the file, not for `.stend/`, because `~/.stend/` is not a project.

### Manifest

Works in every mode and replaces make-based harnesses. A sketch:

```yaml
version: 1                          # of the format, not of stend; default 1
project: orders-api
dir: e2e                            # holds tests/, mocks/ and scenarios/; default "."
source: .                           # the application: a path or { git: <url> }
env_files: [.env]
build:
  run:                              # compiled by the client with its warm GOCACHE,
    - go build -trimpath -o bin/app ./cmd/app      # the image only copies bin/app
  env: { GOOS: linux, CGO_ENABLED: "0" }
compose: { files: [docker-compose.yml] }
app: { service: app, port: 8080, health: /health }
stend:
  aliases: [payments.internal]      # names of stubbed services inside the stand
  postgres: { DB_HOST: postgres, DB_NAME: orders }
reset:
  remigrate: [{ service: app, run: "orders-api migrate reset" }]
coverage: { packages: ./... }
# later phases: keys of the design, which phase 1 rejects as unknown
parallel: 1                         # 3
image: { dockerfile: Dockerfile }   # 5: full build by SHA, without Go on the machine
driver: compose                     # 6: compose | k8s | static
```

- `build.run`: locally this takes seconds; with a remote server `stend submit` uploads the binaries,
  uncommitted changes included. The build key is the image ID, not the digest of the binary: images
  also carry migrations and other files. Mounting the binary instead of building an image stays an
  option if measurements ask for it.
- `image`: BuildKit cache mounts kept on the agent make up for the missing host cache.
- The sidecar joins the stand by itself when the compose files do not describe it, so a project does
  not edit its compose files for stend. A described one is used as is.
- Secrets are referenced by name, never stored in the manifest.

### Sources on this machine

A path in git cannot be right for everyone, and `local.yaml` is missing in every new worktree. So the
paths of a machine are in `~/.stend/config.yaml`:

```yaml
sources_dir: ~/src                  # { git: .../orders-api.git } is looked up as ~/src/orders-api
sources:
  billing: ~/src/billing-service    # a directory with another name, by project
```

Order: `--source <path>` of `stend up` and `stend test`, `.stend/local.yaml`, `sources`, a path in `stend.yaml`,
`sources_dir`. The server checks out the git URL instead.

## State and history

Results stay where the run was executed. There are two kinds of state:

| What | Local | Server |
|---|---|---|
| Live stand: containers, ports, generated files | `.stend/state/` | on the agent, temporary |
| Latest report | `.stend/state/report/`, or `report:` of the manifest | page of the run |
| History: results, reports, logs, coverage, tests archive | `~/.stend/` | SQLite or Postgres, files on disk or S3 |

- **The home directory, not the project**: history survives the removal of a worktree, and one local
  server shows all projects. Runs are keyed by project and record the directory they came from.
  `STEND_HOME` moves it.
- **One format**: the local store is the server's store with another home directory
  (`STEND_HOME`), so there is one implementation. Phase 2 writes:

  ```
  ~/.stend/
    config.yaml        # paths of this machine
    stend.db           # projects, runs, results and stands
    stend.lock         # taken while a new stend migrates stend.db
    runs/<id>/         # report/, coverage/, and log.txt of a run of the agent
  ```

  Phase 5 adds `credentials` (from `stend login`, mode 0600) and the tests archive of a run.
- **`stend suite`** executes here and records here, with or without a local server running.
  **`stend submit`** executes on the server; results are uploaded file by file, and the command prints
  the link. `stend runs list` shows local runs, `--remote` those of the server.
- **The histories are not merged**: local runs often have uncommitted code and would spoil the
  coverage trend of the team. The other direction is useful: `stend rerun <link> --local` repeats a
  run of the server here, with the same tests and the same revision of the application.
- **CI**: with a server the job gets JUnit and the link. Without one the report is an artifact of the
  job and there is no history.
- **Retention**: reports, logs and archives expire; results and coverage percentages are small and
  stay, so trends do not break off.

## CLI

| Group | Commands | Phase |
|---|---|---|
| Project | `init`, `check` (manifest, Docker, sources), `config` (effective values and where they come from) | 1 |
| Stand | `up`, `down`, `ps`, `logs`, `exec`, `open`, `prune` (stands whose directory is gone) | 1 |
| Runs | `suite`, `run`, `report`, `coverage` | 1 |
| History | `runs list`, `runs show`, `rerun`, `cancel`, `env hold` | 2 |
| Server | `server`, `project add/list/rm` | 2 |
| Remote | `agent`, `login`, `submit`, `token`, `rerun --local`, `runs list --remote` | 5 |

`serve`, `mocks`, `db`, `publish` and `scenario` stay as they are.

`stend init` finds the compose files, the application's service and its port, writes `.stend/` and,
if there are no tests, a smoke test. `--source <path|git>` is for a separate test repository,
`--workspace` for the root of a shared one. It never overwrites a file: when `e2e/` already belongs
to another tool, it stops and asks for `--dir`.

## Data model

```
Project -< Variant
   |-< Build    (repo, SHA | digest, build flags) -> image, cached
   '-< Run      variant, build, tests@rev, stend@version, trigger
        '-< Shard --- Lease --- Env
              '-< TestResult -< Artifact
```

- **Variant**: a named configuration. `suite.conf` matrix keys listed in `env` need the application
  recreated, so they become variants; other matrix keys stay inside the suite and go into the
  result ID.
- **Run**: every input is pinned and the tests are kept as an archive, so a rerun reproduces it
  (phase 5). Until then a rerun tests the directory as it is when it starts, and records the
  revision it found.
- **Env** states: `provisioning -> ready -> leased -> (held) -> resetting -> ready`; a failed reset
  leads to `broken -> destroyed`.
- **Lease**: held by a shard or by a user; renewed by the agent. When it expires, the shard returns
  to the queue.
- **TestResult** ID: `orders/create[locale=de]`, without the `NN.` prefixes, so renumbering keeps
  the history.

## Run

1. **Trigger**: CLI, CI job, poller or webhook, cron, rerun. The same inputs join a queued run; a new
   push to a merge request cancels the previous run. The commit gets status `pending`.
2. **Build**: skipped when the key exists.
3. **Shards**: suites are split over `parallel` shards, longest first by past duration. Default is 1:
   one environment, suites in sequence, as today.
4. **Lease**: a warm environment with the same build (reset only), else a warm one with another build
   (replace the application, reset), else a new one, else wait. User and MR before push before cron.
5. **Execution**: results and artifacts are uploaded file by file, so a lost agent loses little. A
   failed suite runs once more as a whole, since its files share state; passing then means `flaky`.
6. **End of a shard**: flush coverage, save mock history and logs, then hold or reset.
7. **End of the run**: merge coverage, set the commit status, comment on the merge request with new
   failures apart from those the main branch already has.

### Environments after a run

History, reports, logs and coverage are kept in the store and need no environment. Editing a test and
rerunning it, stepping through it, or looking at mocks, the database and queues needs a live one:
the run holds it for a time, and its UI opens through the server's proxy. Defaults: local `keep:
always`, CI `keep: never`, server `keep: on-failure` for 30 minutes (in phase 2 the agent holds
the stand of a failed run for `--hold-on-failure`, 30 minutes, and a rerun ends that hold).

The proxy routes by host name, not by path: `<project>.localhost` is the default stand of a
project and `<name>.<project>.localhost` its copy, and `/envs/<id>/` of the server redirects
there. The UI of the sidecar links its pages by absolute paths, so below a path prefix it would
need changes; a host of its own serves it as it is. Browsers resolve every name below `localhost`
to the loopback address by themselves (Safari may not). A stand that is not up gets a page with
its hold and the command that starts it, not a 502.

## Environment drivers

The interface: `Provision`, `Destroy`, `Restart` (with env or build overrides), `Stop`, `Start`,
`Exec`, `Logs`, `Dial` (to the sidecar only). The sidecar is the only way into an environment; it
tunnels to other services (`stend env forward <env> postgres:5432`).

- **compose**: a unique project name; a generated override (compose 2.24+, `!reset` and
  `!override`) that drops fixed container, network and volume names and moves every published port
  to an ephemeral one on `127.0.0.1`, so existing files work unedited and psql or a browser still
  reach the services. An ephemeral port changes when its container restarts, so it is looked up,
  never stored.
- **k8s**: a namespace per environment, from helm, kustomize or manifests; RBAC limited to
  namespaces labelled `stend.io/managed`; ResourceQuota per namespace.
- **static**: an environment someone else started, registered by its sidecar URL; capacity 1.

`exec`, `restart`, `stop`, `start` and `logs` go from the sidecar to the agent, which replaces the
Docker socket in the sidecar. The HTTP contract of `/api/docker/*` stays. This comes in phase 5,
with the separate agents and a sidecar that publishes no port; until then a sidecar with
`stend.docker: true` mounts the socket. Every resource carries the environment ID and lease
expiry; the agent removes orphans after a restart.

## gRPC

Tests stay in hurl, which speaks only HTTP. The sidecar bridges JSON to gRPC:
`POST /api/grpc/<service>/<method>` with `x-grpc-meta-*` and `x-grpc-timeout` headers, descriptors
from server reflection or from a descriptor set. It answers `{code, message, details, headers,
trailers, body}`: HTTP 200 when the call was made, whatever its gRPC code, 502 when the service was
not reached ([API.md](../API.md#9-grpc-apigrpc)). With gRPC codes mapped to HTTP statuses,
`UNAVAILABLE` answered by the service and a service that is down would look the same. It calls one
address, `GRPC_TARGET` of the manifest, and no request can change it, so the bridge is not a proxy
into the stand. Unary calls only: streaming methods are refused. hurl sends one request at a time,
so a conversation needs a stream kept open between requests, with routes and state of its own, and
no suite asks for it.

The gRPC upstreams of a service are played by the mock engine, on its one port: a call is turned into
a JSON request for the rules of the HTTP mocks, and their answer into a message
([API.md](../API.md#510-grpc-calls)). On the wire a gRPC call is an HTTP/2 `POST`, so the matchers,
quotas, delays, scripts and history of the HTTP mocks work for it as they are; a module of its own
would add a second rule format, API and history to learn. The types come from descriptor sets beside
the mocks file: with `.proto` files the user would also have to provide every import and its root,
which buf and protoc already solve. Both sides share `internal/grpctypes`, which finds the types in
descriptors.

## UI

htmx + templ + the existing components, live over SSE. Pages: overview of projects; project console
(rows are commits, columns are suites, with a variant switch); run (inputs, shard timeline, tree of
results, logs, reports); test history; coverage trend; environments; agents and queue.

## Security

- Local mode has no authentication and listens on a loopback address only. It answers the hosts
  `localhost`, the loopback addresses and those of its proxy, any other with 421 (DNS rebinding),
  and refuses a change that a page of another origin asks for on its own routes. Through its
  proxy it refuses any request of such a page (`Sec-Fetch-Site` cross-site or same-site, or an
  `Origin` of another host), a read too, but a top-level navigation, as a link opened in a tab:
  some reads of a sidecar act, as `GET /api/hurl/events` runs the suites, and those it refuses in
  a tab too. The files of a run are
  served in a sandbox (`Content-Security-Policy: sandbox`), so a report cannot use the API.
- Server: OIDC for the UI, project-scoped API tokens for CLI and CI, roles viewer / runner / admin.
- The sidecar is reachable only through the server's proxy; `exec` is limited to its environment.
- Merge requests from forks run foreign code: only after a maintainer approves.

## Phases

Each is useful on its own.

| Phase | Work | Result |
|---|---|---|
| 0 | replace fixed sleeps in suites by hurl's `retry` on the entry that checks the result; no change in stend | faster runs now |
| 1 | `.stend/`, `init`, compose driver, automatic sidecar, `up/down/suite`, host build | stands of different applications, and copies of one, run side by side |
| 2 | `stend server --agent`: history in `~/.stend/`, the runs table as the queue, run page, hold, proxy by host name | history without a running stand |
| 3 | `parallel: N`, warm pool, rerun of failed suites, console, test history, coverage trend | long runs get faster |
| 4 | gRPC bridge | gRPC tests in hurl; independent of 2 and 3 |
| 5 | separate agents (`stend agent`) with the Docker socket of the sidecar behind them, Postgres, S3, authentication, GitLab/GitHub, `submit --wait --junit`, `rerun --local` | checks in merge requests |
| 6 | k8s driver, BuildKit builds, helm chart of stend | environments and server in a cluster |

The server-agent, storage and driver interfaces appear in phases 1 and 2 with one implementation
each; phases 5 and 6 add the second.

Phase 0 was first meant to add long-poll parameters (`wait`, `min`) to the consumer, mock history and
websocket endpoints. Most sleeps in existing suites wait for a database row instead, and `retry`
covers that and the other endpoints alike. It cannot remove every sleep: "the message did not
arrive" and TTL expiry need real time.

### Compatibility

- Changes are additive: `/api/*`, `stend run` and `stend suite` keep working for suites without
  `.stend/stend.yaml`.
- A suite counts as migrated when it passes both ways with the same results.

### Testing

- Scheduler and leases: unit tests with a fake driver and controlled time (failed reset, lost agent,
  new push).
- Drivers: one conformance suite for compose and k8s (kind), including "nothing left after Destroy".
- Isolation: an example project in this repository runs N times in parallel, and each run sees only
  its own mock calls; `parallel: 1` and `parallel: N` give the same results.

## Not doing

Parallel suites inside one environment (they share the database, mock history and queues), a
multi-tenant sidecar, a separate gRPC test format, test selection by coverage, a clustered server,
merging local history into the server's.
