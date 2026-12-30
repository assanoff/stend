# The project and its manifest

A project is a directory with `.stend/stend.yaml`, the manifest of its stand. Commands look for
that file upwards from the working directory, or from the directory of `-C DIR`.

## Start a project

In the repository of a service with a compose file:

```sh
stend init              # write .stend/ and a smoke test
stend check             # list what is missing
stend up                # build the service, start the stand, print its addresses
stend suite --report    # run every suite inside the stand
stend down -v           # remove the stand, its volumes and its state
```

`stend init` prints what it could not find out and leaves it as `TODO` comments in the files. It
never overwrites a file, and stops when there is a manifest here or above.

| It decides | How |
|---|---|
| `project` | from the name of the directory |
| `dir` | `.` when `tests/` holds hurl files or with `--source`, else `e2e`. An `e2e/` without `tests/` belongs to another tool: init stops, and `--dir` names another directory |
| the application | the service `--app` names, else the only one with `build` |
| `app.port` | the first port of the application, else 8080 with a `TODO` |
| `stend.service` | the service `stend`, or one with an image of stend, when the compose files have it |
| `stend.postgres`, `stend.rabbitmq` | from the services with the images `postgres` and `rabbitmq`; a password taken from a variable stays a variable |
| `env_files` | `.env`, when there is one |
| a smoke test | `tests/01.smoke/01.app.hurl`, when `tests/` has no hurl files |

- It reads the compose files with `docker compose config`, so it needs Docker.
- It adds the application in `.stend/compose.yml` when the project has no compose files, or when
  they lack the service `--app` names.
- When it adds the application itself, without `--source`, and the project is a Go module with a
  `main` package in its root or in `cmd/<name>`, it also writes `build.run`, `.stend/Dockerfile` and
  `.stend/Dockerfile.dockerignore`. The build context is then the binary alone, whatever the
  `.dockerignore` of the sources says. Of several commands it takes the root, else the first by
  name, and leaves a TODO with the others; when the sources have a `Dockerfile`, that builds the
  image instead.

## Where the tests live

With the application, so that tests and code change together:

```text
orders/
  .stend/stend.yaml         dir: e2e, source: .
  e2e/tests/  e2e/mocks/  e2e/scenarios/
  cmd/  internal/  docker-compose.yml
```

Or in one repository of tests for many applications, where each project names its sources:

```text
e2e/
  .stend/workspace.yaml     defaults of every project below
  orders/
    .stend/stend.yaml       source: { git: https://git.example.org/shop/orders.git }
    tests/  mocks/  scenarios/
```

For the second layout, run `stend init --workspace` in the root, then
`stend init --source <git URL>` in the directory of each project.

## The files of `.stend/`

| File | In git | Holds |
|---|---|---|
| `stend.yaml` | yes | the manifest |
| `workspace.yaml` | yes | defaults of the projects below it |
| `compose.yml` | yes | the application init adds; read when `compose.files` lists it |
| `Dockerfile` | yes | the image of an application built on this machine |
| `Dockerfile.dockerignore` | yes | its build context: the binary alone |
| `local.yaml` | no | any key of the manifest, for this checkout only |
| `state/` | no | the stands that are up and the latest report |

`stend init` lists `local.yaml` and `state/` in `.stend/.gitignore`.

Later wins: `workspace.yaml`, `stend.yaml`, `local.yaml`. Maps merge by key, any other value is
replaced, and `null` removes the value of an earlier file, as `build: null` in `local.yaml`. An
unknown key is an error. Paths are relative to the project directory, also in `workspace.yaml`.

`stend config` prints every value with the file and line it comes from, secrets hidden: the values
of keys named as a password, secret, token, key, credential or DSN, and the passwords inside the
others, as in `postgres://user:...@db`, `user:...@tcp(db)` and `password=...`. A secret of another
form is printed: look before you paste the output into an issue.

## The manifest

This one is enough for a service with a database, from [examples/basic](../examples/basic/):

```yaml
version: 1
project: example-basic
source: ../app
compose:
  files: [../app/compose.yml]
app:
  service: app
  port: 8080
  health: /health
stend:
  aliases: [prices]        # the mock server answers as http://prices:8080
  postgres: { DB_HOST: postgres, DB_USER: shop, DB_PASS: shop, DB_NAME: shop }
vars:
  host: app:8080
  stend_host: localhost:8081
```

`project`, `app.service` and `app.port` are required.

| Key | Default | Meaning |
|---|---|---|
| `version` | `1` | the version of this format, not of stend (see [below](#the-format-version)) |
| `project` | | lowercase letters, digits and hyphens, not a hyphen first; names the stands |
| `dir` | `.` | holds `tests/`, `mocks/`, `scenarios/` and `seeds/` |
| `source` | | the sources of the application: a path or `{ git: <url> }` (see [Sources](#sources)) |
| `env_files` | none | files with the variables for `${VAR}` here and in the compose files, written as compose reads them |
| `build.run`, `build.env` | none | commands that build on this machine, and their variables (see [Build](#build)) |
| `compose.files` | those compose finds itself | the compose files |
| `compose.env` | none | variables of the compose files; they win over the environment and `env_files` |
| `app.service` | | the service of the application |
| `app.port` | | its port inside the stand |
| `app.health` | none | a path on `app.port` that answers 2xx when the application is ready |
| `stend.*` | | the sidecar (see [below](#the-sidecar)) |
| `vars` | none | variables of the hurl files (see [Variables](tests.md#variables)) |
| `reset.remigrate` | none | the steps that recreate the database, `[{ service, run }]` (see [Resets](tests.md#resets)) |
| `reset.seed` | none | the command that loads a file of `seeds/` from its stdin, `{ service, run }` (see [Seeds](tests.md#seeds)) |
| `coverage.packages`, `coverage.dir` | off; `/covdata` | coverage of the application (see [Coverage](reports.md#coverage)) |
| `report` | `.stend/state/report` | the directory of the latest report |
| `parallel` | `1` | copies of the stand `stend test` uses, 1 to 8 (see [Parallel runs](tests.md#parallel-runs)) |

`report` needs a directory of its own: every report replaces what it finds there. It may not hold
the project, `dir` or the state of the stands.

stend asks `app.health` from this machine, so the compose files must publish `app.port`;
`stend open app` needs that too. When the probes are on another port, use a healthcheck in the
compose file instead.

### The sidecar

```yaml
stend:
  image: ${STEND_IMAGE:-}
  aliases: [prices]
  docker: true
  postgres: { DB_HOST: postgres, DB_USER: shop, DB_PASS: "${DB_PASS}", DB_NAME: shop }
  rabbitmq: { EVENTSOURCE_HOST: rabbitmq }
  centrifugo:
    CENTRIFUGO_WS_URL: ws://centrifugo:8000/connection/websocket
    CENTRIFUGO_TOKEN_SECRET: ${CENTRIFUGO_SECRET}
    CENTRIFUGO_SUBSCRIPTION_SECRET: ${CENTRIFUGO_SECRET}
  grpc: { GRPC_TARGET: "app:9090" }
  consumers: [{ name: orders, exchange: orders, queue: stend.orders }]
```

| Key of `stend` | Default | Meaning |
|---|---|---|
| `service` | `stend` | its service; when the compose files describe it, stend reads only `port` of these keys |
| `port` | `8081` | the API and the UI; not 8080, the port of the mock engine |
| `image` | the release of this binary | the image of stend (see [The image](stands.md#the-image-of-the-sidecar)) |
| `aliases` | none | the names of the stubbed services: `prices` answers as `http://prices:8080` |
| `docker` | `false` | `true` mounts the Docker socket for `/api/docker` |
| `postgres`, `rabbitmq`, `centrifugo`, `consumers` | off | the config of the modules, with the keys of [Modules](sidecar.md#modules) |
| `grpc` | off | the gRPC server of the service, for [`/api/grpc`](#grpc) |

`DB_PORT` defaults to 5432, `EVENTSOURCE_PORT` to 5672, `EVENTSOURCE_USER` and
`EVENTSOURCE_PASSWORD` to `guest`. `consumers` need `rabbitmq`.

#### gRPC

`stend.grpc` lets a hurl file call the gRPC API of the service with JSON, by
`POST /api/grpc/<service>/<method>`.

| Key | Default | Meaning |
|---|---|---|
| `GRPC_TARGET` | | required: the gRPC server, a service of the stand and its port, plaintext |
| `GRPC_DESCRIPTORS` | server reflection | a descriptor set, for a server without reflection |

The path of the set is relative to `dir`, and the file is in `tests/`, `mocks/` or `scenarios/`,
which the sidecar sees: `GRPC_DESCRIPTORS: mocks/orders.binpb`. [The gRPC
bridge](sidecar.md#grpc-bridge) says how to make one and shows the tests.

## Variables and secrets

`${VAR}` and `${VAR:-default}` take the variable from the environment, else from `env_files`,
where a later file wins. So a secret stays in `.env` and the manifest names it.

- An unset variable without a default is an error. The default also replaces an empty value.
- `$$` is a `$`.
- `${VAR}` expands only in strings: `app.port: ${PORT}` is an error.
- `build.run` and the `run` of `reset.remigrate` and `reset.seed` are left as written: a shell runs
  them.
- Without `env_files` compose reads no `.env` either.
- Every file of `env_files` must exist. Git often ignores `.env`: a fresh clone needs its own, or
  `env_files: []` in `local.yaml`.
- The `./.env` that every command loads for its own flags does not count here: stands get the
  environment stend was started with.

## Sources

The sources are the directory of the application: `build.run` runs there, and the compose files
get it as `STEND_SOURCE`. The first that applies:

1. `--source DIR` of `stend up`, `stend test` and `stend check`;
2. `source` in `.stend/local.yaml`;
3. `sources.<project>` in `~/.stend/config.yaml`;
4. a path in `stend.yaml` or `workspace.yaml`;
5. for `{ git: <url> }`, `<sources_dir>/<name of the repository>`.

`~/.stend/config.yaml` holds the paths of this machine (`STEND_HOME` replaces `~/.stend`):

```yaml
sources_dir: ~/src          # { git: .../orders.git } is ~/src/orders
sources:
  billing: ~/src/billing-service
```

stend does not clone: clone the repository into `sources_dir` yourself. A compose file outside
the sources builds the application with `build: { context: "${STEND_SOURCE:-.}" }`, as
[examples/app](../examples/app/compose.yml) does.

`stend up` and `stend test` stop before compose runs when the directory is not found and `source`
is a git URL, there is a `build.run`, or a compose file requires it with
`${STEND_SOURCE:?message}`. `stend check` shows the same problem.

## Build

Without `build.run` compose builds the images from their Dockerfiles. With it, `stend up` first
builds on this machine, with its warm Go cache, and the Dockerfile only copies the binary:

```yaml
build:
  run:
    - go build -trimpath ${STEND_COVER_FLAGS} -o bin/orders ./cmd/orders
  env: { GOOS: linux, CGO_ENABLED: "0" }
```

Each command runs with `sh -e` in the sources. It gets the variables of `env_files`, the
environment, `build.env`, and:

| Variable | Value |
|---|---|
| `STEND_SOURCE` | the directory of the sources |
| `STEND_COVER_FLAGS` | `-cover -coverpkg=<coverage.packages>` when the stand runs with coverage, else empty |
| `GOARCH` | that of the Docker server, unless it is set |

`stend init` writes `build.run` for a `main` package in the root of the module or in `cmd/<name>`.
With it anywhere else, write `build.run` yourself.

## Ports

| Port | Listens | Use |
|---|---|---|
| 8080, fixed | the mock engine | the upstream URLs of the service: `http://<alias>:8080` or `http://<stend.service>:8080`; for a [gRPC upstream](sidecar.md#grpc-upstreams) `<alias>:8080` |
| 8081, `stend.port` | the API and the UI | tests call `/api/<module>` on it |

A stand publishes only the API port of the sidecar, on a free port of 127.0.0.1.

## The format version

`version` changes only when an older stend would misread a manifest, not with every release. This
stend knows version 1, which a manifest without the key has. A manifest of a newer version is an
error that says to update stend.

## Files of another user

stend reads only the files of `.stend/` that belong to you or to root, and takes a symbolic link
there for two files: the link and the file it leads to. What happens with others:

- In a directory anyone can write to that has the sticky bit, as `/tmp`, `/var/tmp` and
  `/dev/shm`, they are passed over with a warning.
- Anywhere else, as in a checkout another user shares, stend stops with an error that names the
  file and its owner.

To read them anyway, list the directory that holds the `.stend/` in `STEND_SAFE_DIRS`: absolute
paths joined by `:`. `*` allows all but those in `/tmp` and the like, which must be named. The
variable counts only in the environment stend starts with, not in `./.env`. The commands that also
work [without a manifest](tests.md#without-a-manifest) can skip the file with `STEND_MANIFEST=0`.

A `./.env` of another user is not loaded, with a warning, unless `STEND_SAFE_DIRS` lists its
directory.
