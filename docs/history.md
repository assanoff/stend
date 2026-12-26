# History and the server

stend records its runs on this machine. `stend runs` prints them, `stend server` shows them in a
browser, and its agent can repeat them.

## Look at past runs

```sh
stend runs list --project orders     # the newest 20; --limit N, --all
stend runs show jqc2                 # one run, by its id or the start of it, in any case
```

`list` prints id, project and copy, status, passed and failed files, start and duration. `show`
prints the inputs of a run, its results by suite with the failed files first, and the paths of its
report, coverage report and log.

| Status | Meaning |
|---|---|
| `queued` | waits for the agent; `held until <time>` when its stand is [held](#hold-a-stand) |
| `running` | a process executes it: `stend suite`, `stend test` or the agent |
| `passed` | every file passed |
| `failed` | a file failed |
| `aborted` | an error stopped it: no suites, a stand that is not up, Ctrl-C, a child of the agent that ended before the run |
| `canceled` | `stend cancel` or the Cancel button stopped it |
| `interrupted` | its process went away |

The process that executes a run renews its heartbeat every 10 seconds. A run whose heartbeat is
older than 60 seconds is marked interrupted by whoever notices first: a command of the history,
`stend server`, its pages or its agent. The server never does that to the runs of its own agent,
which renews their heartbeat before it looks for stale runs: a machine that wakes from sleep keeps
them.

## What is recorded

Every `stend suite` and `stend test`, with a manifest or without, whether a server runs or not.
`stend run` records nothing.

A run keeps its project and directory, its stand and copy, the git revision of the sources and
whether tracked files had changes, the version of stend, and the result of every file in every
matrix variant. Its id is the one the Hurl page of its stend shows.

```text
~/.stend/                STEND_HOME moves it
  config.yaml            the paths of this machine, see Sources in manifest.md
  stend.db               projects, runs, their results and stands (SQLite)
  stend.lock             taken while a new stend migrates stend.db
  server.json            the last stend server
  server.log             the log of stend server -d
  runs/<id>/
    report/              a copy of the report, with --report
    coverage/            a copy of the coverage report, when the run built one
    log.txt              the output of the children of the agent, for its runs
```

- The files are copied when the run ends, after its coverage report. Without a manifest hurl adds to
  the `report/` of the project, so the copy may hold earlier runs too; `stend runs show` says so.
- Without a manifest a project is named after its directory. Its runs join the project of that
  name, but do not change the directory of a project with a manifest.
- `stend server` removes `runs/<id>/` of the runs that ended more than `--retention` ago, at start
  and then every 24 hours. The runs and their results stay in `stend.db`. Nothing else removes them.

Recording prints nothing. When the history cannot be written, the run prints one line,
`[WARN] history: ...`, and goes on unrecorded, with the same output and exit code. When a write
fails once the run has started, stend still records how it ended. Many processes may write at
once. A `stend.db` of a newer stend is refused.

`STEND_HISTORY=0` stops the recording: set it in a CI job, whose history would go with the job. A
value that is not a boolean turns it off too, with a warning. The other commands of the history
still work.

## One run per stand

With a manifest `stend suite` and `stend test` refuse a stand on which another run is running and
name it: wait for it, or test a copy with `--name`. Only recorded runs are checked. Without a
manifest, with `STEND_HISTORY=0` or with a history that cannot be written, two terminals may run on
one stand.

## The server

```sh
stend server --agent        # in the terminal, http://127.0.0.1:7070/
stend server -d --agent     # in the background; returns once it answers
stend server status         # address, process, agent, uptime, log; exit 1 when none runs
stend server restart        # the last server again, in the background, with its address and flags
stend server stop           # SIGTERM, then SIGKILL after 30 s
```

`stend server` is not `stend serve`, the [sidecar](sidecar.md) of a stand.

| Flag | Default | Meaning |
|---|---|---|
| `--addr` | `127.0.0.1:7070`, `STEND_SERVER_ADDR` | a loopback address |
| `--agent` | off | also execute the queue |
| `--workers` | `2` | how many runs the agent executes at once |
| `--hold-on-failure` | `30m` | how long a failed run of the agent holds its stand; `0` holds none |
| `--retention` | `720h` | how long the files of a run stay; `0` keeps them |
| `-d`, `--detach` | off | run in the background, with the log in `~/.stend/server.log`, which each start begins again |

`status`, `stop` and `restart` work from any directory, for a server in a terminal too: it records
itself in `server.json` once it answers. A second server is refused while one runs; with `-d` it
prints the address of the one that runs. A server that was killed leaves `server.json` behind, and
`restart` starts it again. The server logs JSON on stdout and stops on SIGINT or SIGTERM.

The pages follow the history live, also a `stend suite` in a terminal:

| Page | Shows |
|---|---|
| Projects | the projects with their last run, and a form that adds the project of a directory |
| Runs | the runs, newest first, of a project or in a status |
| a run | its status, inputs, results as a tree with the failed first, the log of a run of the agent as it comes, links to its report, coverage report and log, and the buttons Rerun and Cancel |
| Environments | the stands, whether they are up, their hold and last run, buttons that hold or release a stand, and the link to its UI |

The JSON API is in [API.md](API.md#11-stend-server).

### Projects

```sh
stend project add ../orders     # show a project before it has runs
stend project list
stend project rm orders         # hide it; its runs stay, and its next run brings it back
```

`add` takes the project of the directory or of one above it with `.stend/stend.yaml`. Without a
manifest the project is one of the history only, which the agent cannot run. A project with a
queued or running run is not removed.

## Repeat and cancel runs

```sh
stend rerun jqc2     # queue a run that repeats it; prints the id of the new run
stend cancel k7xm    # cancel a queued run, or ask the agent to stop a running one
```

`stend server --agent` executes the queue. Both commands also work while no server runs: the agent
takes the queued run when it starts. `rerun` notes when no agent answers at `--addr` or when a
person holds the stand.

A rerun has the project, directory, stand and copy of the run it repeats. It tests the files and
sources as they are when it starts, not the old revision. It runs every suite with their `vars.env`,
also when the run it repeats had `--only` or `--vars`: these are not recorded. A run tested without a manifest has no
stand and cannot be repeated.

A run of `stend suite` in a terminal cannot be canceled: press Ctrl-C there.

### How the agent works

Every second it takes the oldest queued run whose stand has no running run and is not held, while
fewer than `--workers` run. Runs of one stand go one after another, those of different stands at the
same time. It starts:

```sh
stend -C <dir> up [--name N]                         # only when the stand does not run
stend -C <dir> suite --run <id> --report [--name N]  # --run is internal
```

- `up` has its default flags, not those a person gave it before. When it fails, the run ends
  aborted, without the suite.
- The children get the environment `stend server` started with, without its `./.env`,
  `STEND_HISTORY` and `STEND_MANIFEST`, and with `STEND_HOME` as an absolute path and
  `STEND_AGENT_RUN=<id>`. `${VAR}` of the manifest comes from there and from `env_files`.
- Their output and the lines of the agent, `[AGENT] ...`, go to `runs/<id>/log.txt`.
- A run ends aborted, with the reason, when its directory has no manifest any more or names another
  stand, when the stand is of another checkout, when Docker does not answer, or when a child ends
  before the run does.

| Event | What happens to the children |
|---|---|
| a run is canceled | SIGTERM, SIGKILL after 10 s; the run ends canceled |
| the server stops | SIGTERM, SIGKILL after 5 s; the runs end interrupted |
| the server is killed, Linux | they die with it; what they started is stopped once an agent runs again and finds the run stale |
| the server is killed, other systems | they go on until then, and the agent stops their process group if it still runs the command of that run; not on Windows |
| a cancel or a stop on Windows | the child is killed at once; what it started, `docker exec` and hurl, goes on |

## Hold a stand

```sh
stend env hold orders --for 2h       # the agent runs nothing on it; default 30m, from now
stend env hold orders/b --release    # end the hold of the copy b, whoever holds it
```

The stand is `stend-<project>[_<name>]` or `<project>[/<name>]`, one that a recorded run used.
`stend suite` in a terminal still runs on a held stand.

- When a run of the agent fails, the agent holds its stand for `--hold-on-failure`, so that you can
  look at it. That hold names the run and does not replace a person's hold. A rerun of a run of
  that stand ends it.
- A person's hold replaces any other. A rerun waits for it.
- A rerun queued while its run still runs keeps that run from holding the stand.
- `stend down` ends the hold of the stand it removes. `stend prune` lists held stands and leaves
  them alone.

## The UI of a stand through the server

```text
http://<project>.localhost:7070/          the default stand
http://<name>.<project>.localhost:7070/   the copy <name>
```

`/envs/<stand>/` of the server redirects there. The address stays the same when the port of the
stand changes; `stend open` still opens that port. Browsers resolve every name below `localhost` to
this machine; Safari may not, and then needs the name in `/etc/hosts`.

The path, query and `Host` of a request go to the sidecar untouched, with `X-Forwarded-For`, `-Host`
and `-Proto`. Answers stream back, so live pages work. The proxy looks the sidecar up again after 5
seconds. When a stand is not up, is of another checkout, or its sidecar does not answer, you get a
page that says so, with its hold and the command that starts it; it reloads every 5 seconds.

## Security of the server

The server has no authentication, so it guards against other machines and other sites:

| Request | Answer |
|---|---|
| an `--addr` that is not loopback, or a name that resolves to another address | the server does not start |
| a host name other than `localhost`, a loopback address or the UI of a stand | 421, so that a site whose name resolves to this machine cannot read it |
| to the pages and the API: a change (not GET, HEAD or OPTIONS) from a page of another origin | 403 |
| to the UI of a stand: any request from a page of another origin | 403; it never reaches the sidecar |

The last rule covers reads too, since some act: `GET /api/hurl/events` runs the suites. A request is
of another origin when `Sec-Fetch-Site` is `cross-site` or `same-site`, as from the pages of the
server, or when its `Origin` has another host. The exception is a top-level navigation by GET
(`Sec-Fetch-Mode: navigate`, `Sec-Fetch-Dest: document`): a link opened in a tab or the redirect of
`/envs/<stand>/`. So a frame, an image, a fetch, an EventSource and a form posted in a tab are
refused.

The sidecar's own pages, a typed address and requests without these headers, as curl, hurl and
stend send, pass. So does a browser that sends neither header: it cannot be told apart.
