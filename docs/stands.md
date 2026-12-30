# Stands

A stand is the service under test with everything it needs, started by docker compose on this
machine. This page is about starting, looking into and removing stands.

## Requirements

- Docker with compose 2.24 or later. Go 1.27 or later for `go install`; the
  [archives of a release](../README.md#install) need no Go.
- Go for [coverage reports](reports.md#coverage).
- `hurl` on `PATH` only [without a manifest](tests.md#without-a-manifest) and for
  `stend scenario run`: in a project hurl runs inside the stand, in the image of stend.
- `make` for the `remigrate` and app env resets without a manifest.

## What is real and what is stubbed

| Part | In the stand |
|---|---|
| the service, its database, its broker | real: the containers of its compose files |
| the HTTP services it calls | stubs in the mock server of stend |
| stend | a sidecar container: mocks, SQL, broker, websocket, the hurl runner, the UI |

Strictly these are component tests of one service. stend calls them end-to-end tests in the
everyday sense: they go from the API of the service to its database and queues.

## Start a stand

```sh
stend up
```

It builds the application, runs `docker compose build` and `up -d`, waits until the application
and the sidecar are ready, two minutes at most, and prints the addresses. Ready means that
`app.health` answers 2xx and that the healthchecks the compose files give these two services pass.
Other services are waited for only through `depends_on`.

On a stand that is up it builds again, and compose recreates only what changed: the database and
the broker stay warm.

| Flag | Meaning |
|---|---|
| `--name NAME` | start a [copy](#named-copies) |
| `--source DIR` | the [sources](manifest.md#sources) of the application |
| `--fixed-ports` | publish the ports as the compose files write them, which may open them to the network |
| `--no-cover` | build and run without [coverage](reports.md#coverage) |

The stand remembers `--source`, `--fixed-ports` and `--no-cover`, and the other commands use them
until the next `stend up`.

`stend check` lists every problem that would stop it: of the manifest, Docker and compose, the
sources and the services.

## Find a stand

```sh
stend ps                # the stands with their addresses
stend open              # the UI in a browser; also: stend open app, report, coverage
```

In the root of a workspace `stend ps` lists the stands of all its projects. Free ports change
whenever a container restarts, also when `stend suite` restarts the application for coverage:
`stend ps` prints the current ones, and `stend open` looks them up when you call it.

For scripts, `--json` prints an array, `[]` when nothing is up:

```sh
stend ps --json | jq -r '.[] | select(.name == "") | .ui'
```

| Field | Value |
|---|---|
| `id` | the compose project, `stend-<project>` or `stend-<project>_<name>` |
| `name` | the name of the copy, `""` for the default stand |
| `project`, `dir` | the project of the manifest and its directory |
| `ui`, `app` | the URLs of the sidecar (UI and API) and of the application; `""` when they do not run or publish no port |
| `services` | the services that have a container: `name`, `state`, `health` (`""` without a health check), `exit_code`, `ports` |
| `services[].ports` | `port` in the container, `protocol`, `addr` (host:port on this machine) |

## Look inside and restart

```sh
stend logs -f app                     # the log of one service; without a name, of all
stend exec postgres -- psql -U shop   # any command in a service; exits with its code
stend restart                         # the application, or the service you name
stend remigrate                       # recreate the database by reset.remigrate
```

`stend restart` restarts the container, waits until it is ready as `up` does, and prints the
addresses. It builds nothing and keeps the data and the environment of the container; the services
it depends on do not run again. `stend remigrate` does once, by hand, what `stend suite` does
before a suite with the [`remigrate` reset](tests.md#resets).

## Remove a stand

```sh
stend down        # the containers and networks
stend down -v     # also the volumes and the state
stend prune       # the stands of this machine whose project directory is gone
```

- `down` finds the containers, networks and volumes of the stand by its compose project, not by the
  compose files. It removes the services of every profile, works when the files are broken or gone,
  and leaves the volumes of your other stacks alone, whatever names the files give. Compose before
  2.27 fails here when the container of a service another one depends on was removed by hand: `stend
  up` first.
- `down` also removes the copies [`stend test --parallel`](tests.md#parallel-runs) added:
  `default--2`, `default--3` and so on, or `b--2` with `--name b`. `--name default--2` removes that
  copy alone. Copies you started with `stend up --name` need their own `stend down --name`.
- It finds these copies by their directories in `.stend/state/envs/`, not by the names Docker has.
  A copy another checkout started is left alone, with a warning.
- `down` keeps the data only of named volumes. A database without one, as `postgres` in a compose
  file that mounts nothing for it, starts empty after the next `up`, and Docker keeps its old
  anonymous volume; `down -v` removes that too.
- `down -v` keeps the latest report of the default stand.
- `prune` asks first, unless `-y`. It touches only compose projects all of whose containers carry
  the label `stend.io/managed`.
- `prune` works only with the Docker of this machine, reached through its socket. With a daemon at
  `tcp://` or `ssh://` it stops: the project directories are on another machine and would all look
  gone. For the same reason do not run it in a container that has the socket of its host mounted:
  stend cannot tell that case.

Neither removes the images compose built. List them with:

```sh
docker image ls --filter label=com.docker.compose.project=stend-<project>
```

For a copy the project is `stend-<project>_<name>`.

## Named copies

```sh
stend up --name b
stend suite --name b
stend down --name b
```

A copy runs beside the other stands, with its own database and mock history. Its compose project is
`stend-<project>_<name>`, its state and report are in `.stend/state/envs/<name>/`. Every command
that works on a stand takes `--name`; see [Commands](commands.md).

- Bring copies of one checkout up one after the other: the `build.run` of each writes into the
  same sources. Their suites can then run at the same time.
- A network with a fixed `ipam` subnet cannot have two copies: Docker refuses the overlapping pool.
- A directory of this machine that a service other than the application mounts writable is shared
  by every copy, as two databases on one data directory. `stend up --name` warns about it; use a
  named volume.
- Two checkouts of one project give their stands the same name. Commands refuse a stand started
  from another directory and suggest `--name`.

## What stend changes in the compose files

The files stay as they are. stend writes an override and its other files into
`.stend/state/envs/default/`, and names the compose project `stend-<project>`. A stack you start by
hand with `docker compose` is another project, with its own containers and volumes. stend refuses a
compose project with containers it did not start.

- Every published port moves to a free port of 127.0.0.1, unless `--fixed-ports`.
- A fixed container name is dropped, unless it starts with the compose project, and stays a
  network alias of its service.
- Fixed names of networks and volumes are dropped the same way, except external ones.
- The image of a service with both `build` and `image` gets the compose project for its tag:
  `image: orders:dev` is `orders:stend-<project>`, so a copy does not run the build of another.
  Without `image` compose names it `stend-<project>-<service>`.
- Every service gets the label `stend.io/managed=true`.

Of the variables of compose itself, `COMPOSE_PROFILES` counts; `COMPOSE_FILE`,
`COMPOSE_PROJECT_NAME`, `COMPOSE_ENV_FILES` and `COMPOSE_DISABLE_ENV_FILE` are ignored, as the
manifest says these things.

## The sidecar in the stand

When the compose files have no service `stend.service`, stend adds the sidecar. It:

- mounts `tests/`, `mocks/` and `scenarios/` of `dir` at `/opt/stend`: `stend run` and
  `stend suite` take only files of these three. A directory that was removed and made again, as by a
  switch of branches, is another one: the runs refuse until `stend up` mounts it;
- gets the config files of its modules from the manifest: after a change there `stend up` recreates
  the sidecar;
- joins the networks of the application that are not external, with `stend.aliases`;
- starts before the application, with the mocks of `mocks/mocks.yml`.

An application with `network_mode` or only external networks needs a sidecar in its compose files.

### Describe the sidecar yourself

A sidecar in the compose files is used as it is; stend only mounts the report directory into it,
read-only, for the UI. stend runs `sh` and `hurl` in it, in `/opt/stend`, so it must run the image
of stend, mount `tests/` of `dir` at `/opt/stend/tests` and publish `stend.port`. Its config files
and the variables of its UI runs are its own:

```yaml
services:
  stend:
    image: ghcr.io/assanoff/stend:X.Y.Z
    ports: ["8081"]
    environment:
      HURL_VAR_host: app:8080
      HURL_VAR_stend_host: localhost:8081
    volumes:
      - ./e2e/tests:/opt/stend/tests
      - ./e2e/mocks:/opt/stend/mocks
      - ./postgres.env:/opt/stend/postgres.env:ro
```

### The image of the sidecar

It is `stend.image`, else `ghcr.io/assanoff/stend` at the version of this binary. The image holds
stend and hurl, for `linux/amd64` and `linux/arm64`. Its tags have no `v`: release v0.9.0 is
`0.9.0`; `0.9` is the last release of 0.9, `latest` the last of all.

A stend built from a checkout is not a release and has no image. Build one from the stend
repository:

```sh
GOOS=linux CGO_ENABLED=0 go build -o build/stend ./cmd/stend
docker build -f Dockerfile.local -t stend-dev .
```

Name it in `.stend/local.yaml`, or write `image: ${STEND_IMAGE:-}` in the manifest: a release then
takes its own image, and a checkout names its build in `STEND_IMAGE`. The variable counts only
through that line: `stend init` of a checkout writes `# image:` commented out.

## Without the sources

Only `up`, `test` and a suite that recreates the application need the sources. `ps`, `logs`,
`exec`, `restart`, `remigrate`, `open` and `down` also work when compose files that require
`STEND_SOURCE` do not get it on this machine.
