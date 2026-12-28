# History and the server

stend records its runs on this machine. `stend runs` prints them, `stend server` shows them in a
browser.

## Look at past runs

```sh
stend runs list --project orders     # the newest 20; --limit N, --all
stend runs show jqc2                 # one run, by its id or the start of it, in any case
```

`list` prints id, project and copy, status, passed and failed files, start and duration. `show`
prints the inputs of a run, its results by suite with the failed files first, and the paths of its
report and coverage report.

| Status | Meaning |
|---|---|
| `running` | `stend suite` or `stend test` executes it |
| `passed` | every file passed |
| `failed` | a file failed |
| `aborted` | an error stopped it: no suites, a stand that is not up, Ctrl-C |
| `interrupted` | its process went away |

The process that executes a run renews its heartbeat every 10 seconds. A run whose heartbeat is
older than 60 seconds is marked interrupted by whoever notices first: a command of the history,
`stend server` or its pages.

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
```

- The files are copied when the run ends, after its coverage report. Without a manifest hurl adds to
  the `report/` of the project, so the copy may hold earlier runs too; `stend runs show` says so.
- Without a manifest a project is named after its directory. Its runs join the project of that
  name, but do not change the directory of a project with a manifest.
- A history begun by an older stend may hold runs that its server started: some with the status
  `canceled`, some with their output in `log.txt`. One that never started is marked interrupted.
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
name it: wait for it, or test a copy with `--name`. A run that was killed holds its stand until its
last heartbeat is 60 seconds old. Only recorded runs are checked. Without a manifest, with
`STEND_HISTORY=0` or with a history that cannot be written, two terminals may run on one stand.

## The server

```sh
stend server             # in the terminal, http://127.0.0.1:7070/
stend server -d          # in the background; returns once it answers
stend server status      # address, process, uptime, log; exit 1 when none runs
stend server restart     # the last server again, in the background, with its address and flags
stend server stop        # SIGTERM, then SIGKILL after 30 s
```

`stend server` shows the runs and starts none: `stend suite` and `stend test` do that, in a
terminal or a CI job. It is not `stend serve`, the [sidecar](sidecar.md) of a stand.

| Flag | Default | Meaning |
|---|---|---|
| `--addr` | `127.0.0.1:7070`, `STEND_SERVER_ADDR` | a loopback address |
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
| a run | its status, inputs, results as a tree with the failed first, links to its report and coverage report |
| Environments | the stands, whether they are up, their last run and the link to their UI |

The JSON API is in [API.md](API.md#12-stend-server).

### Projects

```sh
stend project add ../orders     # show a project before it has runs
stend project list
stend project rm orders         # hide it; its runs stay, and its next run brings it back
```

`add` takes the project of the directory or of one above it with `.stend/stend.yaml`. Without a
manifest the project is one of the history only. A project with a running run is not removed.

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
page that says so, with the command that starts it; it reloads every 5 seconds.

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
`/envs/<stand>/`. It opens the pages, not the event streams that run tests, `/api/hurl/events` and
`/api/scenario/events`. So a frame, an image, a fetch, an EventSource, a form posted in a tab and a
link to a run are refused.

The sidecar's own pages, a typed address and requests without these headers, as curl, hurl and
stend send, pass. So does a browser that sends neither header: it cannot be told apart.
