# Commands

Every command with its flags, the environment variables, the exit codes and the output that scripts
may rely on.

```sh
stend [-C DIR] <command> [flags]
```

`stend <command> --help` prints the flags of a command. `-C DIR` runs stend as if it was started in
`DIR`: the project, `./.env` and relative paths are looked up there.

A flag wins over the environment, the environment over a `.env` file in the working directory, which
every command loads, and that over the default.

`--name NAME` means the same everywhere: the [copy](stands.md#named-copies) of the stand to work
on, the default stand without it.

## Projects

They need a project, except `init`, which writes one. See [manifest.md](manifest.md).

| Command | Does |
|---|---|
| `stend init` | write `.stend/` of a project |
| `stend check` | print every problem of the manifest, Docker and compose, the sources and the services |
| `stend config` | print the values of the manifest with the file and line of each, secrets hidden |

| Flag | Of | Meaning |
|---|---|---|
| `--dir DIR` | `init` | the directory of `tests/`, `mocks/` and `scenarios/` |
| `--source DIR\|URL` | `init` | the sources, for tests in a repository of their own |
| `--app SERVICE` | `init` | the compose service of the application; a new name adds it in `.stend/compose.yml` |
| `--workspace` | `init` | write only `.stend/workspace.yaml` |
| `--source DIR` | `check` | the sources, over the manifest and `~/.stend/config.yaml` |

## Stands

They need a project, except `prune`, which looks at every stand of this machine; `ps` also works in
the root of a workspace, and `remigrate` without a manifest. See [stands.md](stands.md).

| Command | Does |
|---|---|
| `stend up` | build and start the stand, print its addresses |
| `stend down` | stop and remove it with its parallel copies |
| `stend ps` | list the stands with their addresses |
| `stend logs [SERVICE]` | print the log of the stand or of one service |
| `stend exec SERVICE -- CMD [ARG...]` | run a command in a service |
| `stend restart [SERVICE]` | restart the application or one service |
| `stend remigrate` | recreate the database; without a manifest, `make remigrate` |
| `stend seed NAME...` | load `seeds/NAME.sql` into the database, in this order, without a reset (see [Seeds](tests.md#seeds)) |
| `stend open [app\|report\|coverage]` | open the UI, the application or a report in a browser |
| `stend prune` | remove the stands whose project directory is gone |

| Flag | Of | Meaning |
|---|---|---|
| `--name NAME` | all but `ps`, `prune` | the copy |
| `--source DIR` | `up` | the sources, over the manifest and `~/.stend/config.yaml` |
| `--fixed-ports` | `up` | publish the ports as the compose files write them |
| `--no-cover` | `up` | build and run without coverage |
| `-v`, `--volumes` | `down` | also remove the volumes and the state |
| `--json` | `ps` | print a [JSON array](stands.md#find-a-stand) |
| `-f`, `--follow` | `logs` | keep printing new lines until Ctrl-C |
| `-n`, `--tail N` | `logs` | only the last N lines of each container; `0` prints all |
| `-y`, `--yes` | `prune` | do not ask |

## Tests and reports

`test` needs a project; the others also work [without a manifest](tests.md#without-a-manifest). See
[tests.md](tests.md) and [reports.md](reports.md).

| Command | Does |
|---|---|
| `stend test [DIR]` | bring the stand up or rebuild what changed, then run every suite |
| `stend suite` | run every suite with its resets, matrix and app env |
| `stend run <suite\|dir\|file.hurl>` | run a part on the current state, without resets; `stend suite --only` runs it with them |
| `stend report open` | open the latest HTML report |
| `stend coverage report` | build a coverage report |
| `stend coverage open` | open the coverage report |

| Flag | Of | Meaning |
|---|---|---|
| `--name NAME` | all | the copy; needs a manifest |
| `-r`, `--report` | `test`, `suite`, `run` | leave the HTML, JSON and JUnit reports |
| `-v`, `--verbose` | `test`, `suite`, `run` | verbose hurl output |
| `--source DIR` | `test` | the sources, over the manifest and `~/.stend/config.yaml` |
| `--no-build` | `test` | test a stand that is up as it runs |
| `--parallel N` | `test` | run the suites on N copies, 1 to 8; default: `parallel` of the manifest, else 1 |
| `--url URL` | `suite` | the stend without a manifest; `STEND_URL`, default `http://localhost:8081` |
| `--only SUITE` | `test`, `suite` | only this suite or `.hurl` file of one, [with its resets](tests.md#run-a-part); repeat it for more |
| `--vars FILE` | `test`, `suite`, `run` | a variables file in place of `vars.env`; repeat it, the later wins |
| `--data DIR` | `coverage report` | the counters; default: those of the stand, else `report/coverage/data` |
| `--src DIR` | `coverage report` | the root of the service's module; default: the sources; required without a manifest |
| `--title TITLE` | `coverage report` | the title of the report |
| `--out DIR` | `coverage report`, `coverage open` | the directory of the report; default: `coverage/` in that of the stand, else `report/coverage` |

## Mocks, SQL and messages

They talk to a running stend. See [sidecar.md](sidecar.md#use-it-from-the-command-line).

| Command | Does |
|---|---|
| `stend mocks list` | print the mocks of the current session |
| `stend mocks load <file>` | add mocks from a YAML or JSON file |
| `stend mocks reset` | reset the sessions |
| `stend db query <sql>` | run read-only SQL, print the rows as JSON |
| `stend db exec <sql>` | run SQL that changes data, print `rows_affected` |
| `stend db truncate <t1,t2>` | `TRUNCATE ... CASCADE` |
| `stend db insert <json>`, `stend db update <json>` | a structured insert or update |
| `stend publish` | publish a message to the broker |

| Flag | Of | Meaning |
|---|---|---|
| `--url URL` | all | the stend to talk to; `STEND_URL`, default: the sidecar of the stand, else `http://localhost:8081` |
| `--name NAME` | all | the sidecar of the copy; not together with `--url` |
| `--reset` | `mocks load` | reset the mocks before loading |
| `--force` | `mocks reset` | also drop locked mocks |
| `--restart-identity` | `db truncate` | reset the sequences |
| `-e`, `--exchange` | `publish` | the exchange; required |
| `-k`, `--routing-key` | `publish` | the routing key; required |
| `-p`, `--payload` | `publish` | the JSON body, or `@file`; required |

## Scenarios

They run on this machine. See [Scenarios](cases.md#scenarios).

| Command | Does |
|---|---|
| `stend scenario run <file>` | compile and run a scenario; `-v` for verbose hurl output |
| `stend scenario compile <file>` | print it as `.hurl`; `--out FILE` writes it, `--vars-out FILE` writes its `vars.env` |
| `stend scenario import <file.hurl>` | print a one-step scenario of a `.hurl` file; `--out FILE` writes it |

## History

They work on `~/.stend/` from any directory, with or without a server running. An `<id>` may be the
start of the id of a run, in any case, when no other run starts so. See [history.md](history.md).

| Command | Does |
|---|---|
| `stend runs list` | the runs, newest first |
| `stend runs show <id>` | a run: inputs, results by suite, files |
| `stend rerun <id>` | queue a run that repeats it, for the agent |
| `stend cancel <id>` | cancel a queued run, or ask the agent to stop a running one |
| `stend env hold <stand>` | hold a stand off the agent |
| `stend project add [dir]` | add the project of a directory to the pages |
| `stend project list` | the projects of the history |
| `stend project rm <name>` | hide a project; its runs stay |
| `stend server` | the history in a browser; its flags are in [history.md](history.md#the-server) |
| `stend server status`, `stop`, `restart` | the server of this machine |

| Flag | Of | Meaning |
|---|---|---|
| `--project NAME` | `runs list` | only the runs of the project |
| `--limit N` | `runs list` | the newest N runs; default 20 |
| `--all` | `runs list` | every run |
| `--addr HOST:PORT` | `rerun` | the server asked whether its agent runs; `STEND_SERVER_ADDR`, default `127.0.0.1:7070` |
| `--for DURATION` | `env hold` | how long; default `30m` |
| `--release` | `env hold` | end the hold instead, whoever holds the stand |

## Others

| Command | Does |
|---|---|
| `stend serve` | start stend itself, as in the sidecar; its flags are in [sidecar.md](sidecar.md#stend-without-a-stand) |
| `stend version` | print the version |

## Environment variables

| Variable | Meaning |
|---|---|
| `STEND_HOME` | the directory of stend's own files, in place of `~/.stend` |
| `STEND_MANIFEST` | `0` makes the commands that also work without a manifest ignore it |
| `STEND_HISTORY` | `0` records no runs |
| `STEND_SAFE_DIRS` | directories whose `.stend/` may belong to [another user](manifest.md#files-of-another-user) |
| `STEND_URL` | `--url` of `suite`, `mocks`, `db` and `publish` |
| `STEND_SERVER_ADDR` | `--addr` of `server` and `rerun` |
| `STEND_PORT`, `STEND_LOG_LEVEL`, `STEND_WORKSPACE`, `STEND_MOCKS_DIR`, `STEND_INITIAL_MOCKS` | the flags of [`stend serve`](sidecar.md#stend-without-a-stand) |
| `STEND_DOCKER_PROJECT`, `STEND_DOCKER_SOCKET` | the [Docker module](sidecar.md#docker) of `stend serve` |
| `HURL_VAR_<name>` | a hurl variable of the runs started in the UI |
| `NO_COLOR` | set, hurl in a stand prints no colors |

stend sets `STEND_SOURCE` for the compose files and the build, `STEND_COVER_FLAGS` for the
[build](manifest.md#build), and `STEND_AGENT_RUN` for the children of the agent.

## Exit codes

| Code | When |
|---|---|
| 0 | success, and `--help` |
| 1 | any failure: a failed file, an error, wrong flags, a report that could not be saved, no server for `stend server status` |
| that of the command | `stend exec` |

`stend down` without a stand to remove, and `stend ps` with none up, exit 0.

## Output for scripts

Results go to stdout, progress and warnings (`[INFO]`, `[WARN]`) to stderr. These stay as they are:

| Output | Of |
|---|---|
| `SUITE: passed=N failed=M (files=K)` | `suite`, `test`: one line on stdout when every file ran; K = N + M, a file counts once for every matrix variant |
| [the JSON array](stands.md#find-a-stand) | `ps --json`: fields are added, never renamed |
| the id of the new run | `rerun`: the only line on stdout |

A run that an error or Ctrl-C stopped prints no `SUITE` line. In a parallel run the line has no
name of a copy in front.
