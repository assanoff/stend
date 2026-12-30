# Tests

Tests are Hurl files, grouped into suites. This page covers how to lay them out, reset the data
between them and run them, on one stand or on several.

## Run them

```sh
stend test                            # bring the stand up or rebuild it, run every suite
stend suite                           # run every suite on the stand that is up
stend suite --only 02.orders          # run one suite or file, with its resets
stend run 03.prices/01.request.hurl   # run one file or suite, without resets
```

| | `stend test` | `stend suite` | `stend run` | [the UI](sidecar.md#the-ui) |
|---|---|---|---|---|
| builds and starts the stand | yes | no | no | no |
| resets of `suite.conf` | yes | yes | no | `none` and `truncate`, or on the current data |
| seeds of `suite.conf` | yes | yes | no | no |
| matrix | yes | yes | yes for a suite, without app env | yes for a suite, without app env |
| recorded in the [history](history.md) | yes | yes | no | no |
| runs a part | `--only` | `--only` | its argument | a suite or a file |

`--report` leaves the [HTML report and `junit.xml`](reports.md), `-v` prints every request and
response, `--name N` tests a [copy](stands.md#named-copies). Exit code 0 means that every file
passed. Ctrl-C stops the run.

`stend run` looks a suite or a file up in the working directory, then in `dir` and in `tests/` of
`dir`. It runs on the data that is there; for a run with resets use `--only`.

`stend suite` and `stend run` use the stand as it is. After a change of the manifest, such as a new
name in `stend.aliases`, run `stend test` or `stend up`; `vars` and `reset` apply without it. A run
warns when the manifest, with its variables expanded, is not the one of the last `stend up`. It does
not look into the compose files and the env files.

### Run a part

```sh
stend suite --only 02.orders                   # one suite, with its resets and matrix
stend suite --only 02.orders --only 03.prices  # two suites
stend suite --only 02.orders/01.create.hurl    # one file, after the before reset of its suite
stend test --only 02.orders --report           # the same with the stand brought up, and a report
```

- The parts run in the order of the project, not of the flags. Of several files of one suite,
  `before` runs once and `between` between them. A file and its whole suite is the suite.
- A value that names no suite or file of one is an error that lists the suites; nothing runs. A
  suite that `suite.list` or `.suiteignore` leaves out is one too: only `stend run` runs it.
- The run is recorded with the files that ran. With `--parallel` there are never more copies than
  suites that run.

### `stend test`

`stend test [DIR]` is `stend up`, then `stend suite`. `DIR` means the same as `-C DIR`; with `-C` a
relative `DIR` starts in the directory of `-C`. Without a manifest, or with `STEND_MANIFEST=0`, it
fails.

- A stand that is up is built again, so a change of the code is never left untested. Caches are
  reused and compose recreates only what changed: the database and the broker stay warm.
- The stand keeps the `--source`, `--fixed-ports` and `--no-cover` of the last `stend up`;
  `--source` replaces the first.
- `--no-build` tests a stand whose application and sidecar run as it is. It is faster, and tests
  the build the stand has.
- A stand on which another recorded run is running [is refused](history.md#one-run-per-stand), not
  rebuilt under it.
- The coverage report, which restarts the application, is made only with `--report`.
- The stand stays up: the last lines are its addresses and the `stend down` that removes it.

## Lay out the suites

```text
tests/
  suite.list              optional: suites to run, in order, one per line
  .suiteignore            optional: suites to skip, unless suite.list exists
  02.orders/
    vars.env              optional: hurl variables of every file of the suite
    suite.conf            optional: resets, seeds and matrix
    doc.md                optional: a description shown in the UI
    suite.json            optional: the case of the suite
    01.create.hurl        files run one by one, in name order
    01.create.json        optional: the case of 01.create.hurl
mocks/mocks.yml           optional: the mocks the sidecar starts with
seeds/orders-10k.sql      optional: data a suite.conf names (see Seeds)
scenarios/
  checkout.scenario.yaml
```

A suite is a directory right in `tests/` with `*.hurl` files right in it; the `NN.` prefix only fixes
the order. Other `*.hurl` files, those in `tests/` itself, in deeper directories or behind a symbolic
link to a directory, do not run: a run of all suites warns of them. Name what is no test in
`.suiteignore`. A suite of `suite.list` without `*.hurl` files is an error.
See [examples/basic](../examples/basic/tests/) for four suites. A line that starts with `#` in
`suite.list`, `.suiteignore` and `suite.conf` is a comment.

## Write a test

A test calls the service, then checks what it stored and what it sent. `host` and `stend_host` are
[variables](#variables) of the manifest; `stend init` writes only `host`, so add the other:

````hurl
POST http://{{host}}/orders
{"sku": "tea", "quantity": 3}
HTTP 201
[Captures]
id: jsonpath "$.id"

QUERY http://{{stend_host}}/api/querier
```
SELECT total FROM orders WHERE id = {{id}}
```
HTTP 200
[Asserts]
jsonpath "$[0].total" == 1350

GET http://{{stend_host}}/api/mockserver/api/history
[Query]
path: ^/prices/tea$
HTTP 200
[Asserts]
jsonpath "$" count >= 1
````

[API.md](API.md) lists what tests can call on stend.

### A gRPC service

hurl speaks only HTTP, so a test calls a gRPC service through the sidecar, with JSON:
`POST http://{{stend_host}}/api/grpc/<service>/<method>`. [The gRPC
bridge](sidecar.md#grpc-bridge) has the config and examples. Unary calls only. The gRPC services it
calls itself are [mocked](sidecar.md#grpc-upstreams) like HTTP ones, by rules in `mocks/mocks.yml`.

## Variables

```yaml
vars: { host: "app:8080", stend_host: "localhost:8081" }   # .stend/stend.yaml
```

hurl runs inside the stand, so these are addresses inside it: the service and port of the compose
files, and `localhost:<stend.port>` for stend itself. `stend init` writes both. `stend_host` is a
convention: without it in `vars` a test that uses it fails with "you must set the variable
stend_host".

Each file runs as

```text
hurl --test --jobs 1 <file> --variables-file vars.env --variable <name>=<value>...
```

`--variable` gets `vars` of the manifest, then the values of the matrix, so both win over
`vars.env`. Runs started in the UI of a sidecar stend adds get `vars` too.

`--vars FILE` of `stend test`, `suite` and `run` replaces the `vars.env` of every suite; repeat it
to overlay files, the later wins. A name in these files also wins over `vars` of the manifest; only
the matrix wins over it. A file that does not exist is an error, before anything runs. With a
manifest the files must be in `tests/`, `mocks/` or `scenarios/`, which the sidecar sees.

## Resets

`suite.conf` says how to reset the database before the suite and between its files:

```ini
before  = truncate-restart:orders   # before the suite; default: remigrate
between = none                      # between its files; default: none
```

| Reset | Does |
|---|---|
| `none` | nothing |
| `truncate:t1,t2` | `TRUNCATE t1, t2 CASCADE` through the querier |
| `truncate-restart:t1,t2` | the same with `RESTART IDENTITY` |
| `remigrate` | each step of `reset.remigrate`, run with `sh -e` in its service |

```yaml
reset:
  remigrate:
    - { service: app, run: app migrate reset }   # a command of your service
```

Without `suite.conf` a suite uses `before = remigrate`. When a suite needs `remigrate` and the
manifest has no `reset.remigrate`, the run stops before anything runs. An unknown reset falls back
to `remigrate` with a warning; a key, a section or a line of `suite.conf` that stend does not know is
an error, and nothing runs. The UI cannot `remigrate`: it does not start such a suite, and shows
the `stend suite --only` that runs it.

### Mocks and their history

These resets are of the database alone. The mocks a test adds and the history of requests stay for
the files, suites and runs after it, until the sidecar is recreated. A file that counts requests, or
must not meet the mocks of another, starts with:

```hurl
POST http://{{stend_host}}/api/mockserver/api/reset
HTTP 200

POST http://{{stend_host}}/api/mockserver/mocks/reload
HTTP 200
```

`reset` empties the history and drops every mock, also those of `mocks/mocks.yml`; `reload` loads
that file again. After `reset` alone the service gets a [666](sidecar.md#mock-server), except from
the mocks that have `state: { locked: true }` in the file. `reload` alone drops the mocks of the
tests and keeps the history.

## Seeds

A seed is data that exists before a test: `seeds/<name>.sql`, beside `tests/`. `suite.conf` names
the seeds of a suite, without `.sql`:

```ini
before = truncate-restart:orders
seed   = catalog, orders-10k      # loaded in this order after every reset
```

They are loaded after `before`, and after every `between` that is not `none`; with a matrix, for
each combination. The manifest says how:

```yaml
reset:
  seed: { service: postgres, run: psql -v ON_ERROR_STOP=1 -U shop -d shop }
```

The command gets the file on its stdin and runs with `sh -e` in the container of the service.
stend does not read the SQL. Without `ON_ERROR_STOP=1` psql exits 0 after an error in the file, and
the suite would run on half of the data.

- A seed that fails stops the run, as a reset does.
- `seed` with `before = none`, a file that is not there and a manifest without `reset.seed` are
  errors before anything runs.
- `stend seed catalog orders-10k` loads seeds by hand, without a reset before them.
- For many rows use `COPY`, `generate_series` or one transaction (`BEGIN; ... COMMIT;`): 10 000 rows
  took 0.2 s by `COPY`, 0.7 s as `INSERT`s in one transaction and over 29 s as ones that each commit.
- Only `stend suite` and `stend test` load seeds: `stend run` does not, and the UI does not start a
  suite with a seed unless you run it on the current data.

## Matrix

A matrix runs the suite once for every combination, each with the resets. Combinations over 64 are
left out with a warning.

```ini
env = FEATURE_X           # keys that are environment of the service

[matrix]
locale    = en, de        # a hurl variable
FEATURE_X = off, on       # listed in env: the application is recreated with it
```

- Before a combination of keys listed in `env`, `stend suite` recreates the application with that
  environment, and with its own again after the suite, also when the run stops on an error or a
  Ctrl-C. After a run that was killed the next one does it first, with a warning.
- `""` is the empty value: `FEATURE_X = "", on` runs once with `FEATURE_X` set to the empty string.
  A value left out, as in `FEATURE_X =` or after a trailing comma, is none, and a key without
  values is not in the matrix.
- The UI runner skips the keys of `env` with a warning. `stend run` passes them as hurl variables
  and does not recreate the application.

## Wait for a result

Wait for a result that comes later, such as a row a worker writes or a webhook, with hurl's retry
on the entry that checks it. It runs again until its asserts pass, so the test waits only as long
as needed. This one counts, so it starts with a [clean history](#mocks-and-their-history):

```hurl
POST http://{{stend_host}}/api/mockserver/api/reset
HTTP 200

POST http://{{stend_host}}/api/mockserver/mocks/reload
HTTP 200

POST http://{{host}}/orders
{"sku": "tea", "quantity": 1}
HTTP 201

GET http://{{stend_host}}/api/mockserver/api/history
[Options]
retry: 20
retry-interval: 500ms
[Query]
path: ^/prices/tea$
HTTP 200
[Asserts]
jsonpath "$" count == 1
```

Use a fixed pause, `/api/sleep`, only to show that something did not happen or that a TTL expired.
[examples/faults](../examples/faults/tests/02.database/01.away.hurl) waits for a database that
comes back.

## Parallel runs

```sh
stend test --parallel 4     # or parallel: 4 in the manifest, which the flag overrides
```

It spreads the suites over copies of the stand, 8 at most, each with the memory of a stand. The
first copy is the stand itself; the others are the named copies `default--2`, `default--3` and so
on, or `b--2` with `--name b`. There are never more copies than suites.

- A free copy takes the next suite and runs it whole, with its resets and matrix. A suite that
  needs what another suite left behind does not fit such a run.
- The suites that took longest go first, after those without a time. The time of a file is that of
  the last run of the history that has it and passed or failed, so a run with `--only` keeps the
  times of the other suites. Without any the order is that of `stend suite`.
- `build.run` runs once: the first copy starts, then the others together, with its sources and
  coverage and on free ports. `compose build` runs for each and takes the images from its cache.
  Suites start when every copy is up.
- With `--no-build` the copies that run stay as they are; one that does not is still built.
- It is one run of the history, on the first stand, with one `SUITE` line and one exit code. Every
  line of a copy starts with its name, `[default--2]`. The Hurl page of a copy shows its files.
- An error that is not a failed file, as of a reset or of a copy that does not come up, and Ctrl-C
  stop all copies.
- The copies stay up for the next run. The output ends with the `stend down` of each, and the one
  that removes them all.

With `--report` there is [one report](reports.md#a-parallel-run) for all copies.

## Without a manifest

`stend suite`, `run`, `report`, `coverage`, `remigrate` and the client commands also work without
`.stend/stend.yaml`, or with `STEND_MANIFEST=0`, which makes them ignore it: use that to compare
both ways during a migration.

```sh
stend suite --url http://localhost:18081
stend suite --url http://localhost:18081 --only 01.smoke --vars staging.env
```

- hurl runs on this machine and must be on `PATH`; `vars.env` holds the addresses.
- `stend suite` talks to the stend at `--url`, `STEND_URL` or `http://localhost:8081`, for its
  `truncate` resets and its live progress. With a manifest `--url` is an error, and `STEND_URL` is
  not used, with a warning.
- `seed` in `suite.conf` is an error: seeds need the stand of a manifest.
- `remigrate` runs `make -C <project> remigrate`. The matrix keys of `env` run
  `make -C <project> app-env-set ENV="FEATURE_X=on"`, then `app-env-reset`.
- The report goes to `report/`.

[examples/running-env](../examples/running-env/) tests an environment stend did not start.

## Test cases and scenarios

A description of a test for a reader, and tests written as steps in YAML, are in
[cases.md](cases.md).
