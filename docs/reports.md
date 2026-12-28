# Reports

`--report` leaves a report of the run for people, programs and CI. With coverage on, it also shows
which code of the service the tests ran.

## The report of a run

```sh
stend test --report       # also: stend suite --report, stend run --report
stend report open         # or: stend open report
```

| File | Form |
|---|---|
| `index.html` | the page of the run, with the requests and responses in `store/` |
| `report.json` | the same for programs |
| `junit.xml` | JUnit, for CI systems |

They are in the directory `report` of the manifest, `.stend/state/report` by default, for a copy in
`.stend/state/envs/<name>/report`, and without a manifest in `report/`. Each run replaces the
report of the one before; [the history](history.md) keeps a copy. Without a manifest every run adds
to the report that is there: remove `report/` to start a new one.

## Secrets in a report

A report holds the requests and answers of the tests as they were sent: tokens, passwords and
personal data too, also those of a `--vars` file. So does the copy in the history, in `~/.stend/`.
Use credentials made for tests, look into a report before you send it, and do not publish it as an
artifact of a public repository, where others can download it.

## In CI

`junit.xml` has a `testsuite` for every suite, `tests/02.orders`, and in it a `testcase` for every
run of a file, with its time and its failure or error as hurl words it. The name of a `testcase` is
the path of the file, and the matrix variant when the suite has one:
`tests/02.orders/01.create.hurl [locale=en]`.

GitLab takes it as `artifacts:reports:junit`. [examples/ci](../examples/ci/) has the jobs for GitHub
and GitLab.

hurl reports nothing of a file it cannot parse: such a file fails the run, but it is in none of
the three files. A run of nothing but such files leaves no report, and in a stand removes the earlier
one.

## When a run stops or the report is missing

In a stand the report comes to this machine at the end of the run, also after an error or Ctrl-C,
with the files that ran. A copy that fails is tried three times in all, each failure a `[WARN]`.

When a run that ran all its files still has no report, it prints its `SUITE` line and no link to a
report, and exits non-zero. The history keeps it passed or failed, as its files went, with the
error of the report.

## A parallel run

`stend test --parallel N --report` leaves one report, in the report directory of the first stand.
Its three files list the tests in the order of `stend suite`, whichever copy ran them and when, so
the reports of two runs compare.

After an error it has the files that ran. When the report of one copy is lost, the run leaves the
report of the others, with its link. When the reports cannot be merged, the earlier report stays and
the run exits 1, also when every file passed.

## Coverage

```yaml
coverage: { packages: ./... }        # .stend/stend.yaml
build:
  run: ["go build -trimpath ${STEND_COVER_FLAGS} -o bin/orders ./cmd/orders"]
  env: { GOOS: linux, CGO_ENABLED: "0" }
```

```sh
stend test --report
stend open coverage                  # or: stend coverage open
```

| Key of `coverage` | Default | Meaning |
|---|---|---|
| `packages` | those of the main module, the default of `go build -cover` | `-coverpkg`, separated by commas or spaces |
| `dir` | `/covdata` | where the application writes its counters: an absolute path in its container |

After the run stend stops and starts the application, so that Go writes the counters, and builds
the report into `coverage/` of the report directory. `stend suite` does it after every run,
`stend test` only with `--report`.

- An application built by its own Dockerfile needs `go build -cover` there.
- A stand that was up before the manifest had `coverage` goes on without it, also in `stend test`,
  which says nothing: run `stend up` once after you add the key.
- `stend up --no-cover` starts a stand without coverage.
- When `stend up` builds another binary, it drops the counters of the one before.
- In a parallel run the counters of all copies add up. When one copy does not write its counters,
  there is a warning and no coverage report.
- `stend coverage report` builds the report again from the counters of the stand.

The report is an index of files with their percentages, plus the `coverage-go.html` of Go. It has
the packages built into the application: one in the sources that cannot be built, for a module this
machine lacks, does not matter. A package of the application that the sources no longer have is
left out with a warning.

### Without a manifest

1. Build the service with `go build -cover` and run it with `GOCOVERDIR` set to a directory; stend
   reads `report/coverage/data` by default.
2. Run the tests, then stop the service gracefully: Go writes the counters when the process exits.
3. Build the report and open it:

```sh
stend coverage report --src ../orders --data report/coverage/data --out report/coverage
stend coverage open
```
