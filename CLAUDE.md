# stend: developer guide for coding agents

## What stend is

One Go binary for end-to-end tests of an API service. `stend up` starts a stand:
the service, its database and broker, and stend itself as a sidecar (mocks, SQL,
broker, websocket, hurl runner, UI), by docker compose. `stend suite` runs Hurl
files inside it. `stend server` keeps and shows the history of runs.

Principles that decide design questions:

- **stend tests a service**: it answers whether the service behaves correctly. Speed,
  deployment and scheduling are the job of other tools (`ROADMAP.md`, "Not doing").
  A need of one service or suite is not a reason for a core feature. A new manifest
  key, flag or command needs the lead's design first. What you find on the way goes
  to `docs/backlog/`, not into the same change: a file an item, `worth: yes|no|later`,
  as `~/.claude/plugins/marketplaces/umputun-cc-thingz/plugins/workflow/skills/backlog/SKILL.md`
  says.
- **One engine.** Local and CI runs are the same `stend suite` on a stand. `stend
  server` only shows them; there is never a second way to run a test.
- **Local first.** `stend test [DIR]` brings the stand up and runs everything.
- **Resources grow linearly** with parallel runs, and are capped.
- **Simpler wins.** Measure first: build what a measurement or real use asks for.
- **Extras are wrappers or modules** (a protocol, a k8s environment), never in the
  core.
- **No manifest, no change.** A project without `.stend/stend.yaml` behaves as
  before; `/api/*`, `stend run` and `stend suite` keep working for it.

## Layout

| Path | Holds |
|---|---|
| `cmd/stend` | `main`, and `doc.go`, a short overview |
| `internal/cli` | commands and flags (go-flags), one file per command or group |
| `internal/core` | the sidecar's HTTP server, config and module registry |
| `internal/plugins/*` | sidecar modules: routes, API docs, UI (`templates/`) |
| `internal/mock` | mock store and engine |
| `internal/grpctypes` | message types of gRPC services, for the bridge and the mocks |
| `internal/hurl` | the only runner: discovery, suites, resets, hurl, reports |
| `internal/scenario` | scenario bundles, compiled to `.hurl` |
| `internal/manifest` | `.stend/` files: find, read, expand |
| `internal/environ` | stands and their drivers; `compose/` is docker compose |
| `internal/stand` | finds a stand that is up |
| `internal/history` | runs, projects, stands (SQLite in `STEND_HOME`) |
| `internal/server` | `stend server`: API, pages, proxy |
| `internal/scaffold`, `internal/coverage` | `stend init`; coverage reports |
| `internal/ui` | shell, assets, SSE, API docs model |
| `internal/golden`, `internal/standtest` | test helpers: goldens; real Docker |

Docs: the user documentation is `docs/*.md`, a page for a subject (`docs/README.md`
is the index), and changes with behavior; `README.md` and `cmd/stend/doc.go` stay
short: a quick start and links, nothing more. HTTP API in `docs/API.md`; small
projects that run in `examples/`; design in `docs/design`; plans in `docs/plans`. The UI is templ + htmx with its own CSS; assets are embedded, with no
CDN, frontend build or UI kit.

## Go rules

Load the `go:go` skill (spf13) before writing Go. Navigate and research Go code
with LSP (gopls), not grep; grep is for strings, comments and configs. Where old
code differs from a rule, follow the rule in new code and leave the old alone.
**(!)** marks the rules broken most often.

- **(!) Error messages** are lower case, say what was being done and to what, and
  do not start with "failed to" or "error": `fmt.Errorf("load config %s: %w", p, err)`.
  Where the user can act, say how ("stend up starts it").
- Wrap with `%w`. Callers that branch get a sentinel (`ErrNotFound`,
  `environ.ErrNotRunning`) and `errors.Is`, never string matching.
  Return an error or log it, not both.
- **(!) Current Go and stdlib** (go 1.27): `slices`, `maps`, `cmp.Or`,
  `errors.AsType`, `wg.Go`, `range n`, `any`. No `sort.Slice`.
- **(!) Context** comes first in anything that does I/O, and is passed on. No
  `context.Background()` below the command entry point, except for cleanup that
  must outlive a canceled context, with a timeout. Requests use
  `http.NewRequestWithContext`.
  Every goroutine has a known stop, and someone waits for it.
- Interfaces belong to the consumer and are small; return concrete types. A hook
  with one action is a function type; a dependency with state is an interface.
- Pass dependencies (logger, DB, runner, writers) explicitly, never in a context.
  No new mutable package variables; existing function variables that tests swap
  are not a pattern to copy without need. Inject a logger into new types rather
  than adding package-level `slog` calls.
- Packages are named after what they do; no `utils`, `common` or layer packages.
  Export only what another package uses. Prefer a file to a new package.
- Comments are full sentences in plain English that say what holds and why; every
  exported symbol has one, and a new package has a package comment.
  Limits and timeouts are named constants; bound whatever comes from outside.
- **(!) 80 columns:** a `func` written on one line (method or literal) must fit in
  80 columns, tab = 4. Otherwise put the body on its own lines.
- A new dependency needs a reason in the report; stdlib and skit come first.
- After editing `.templ` run `make generate-templ` and keep the `*_templ.go`
  files: they are committed and CI checks them. Do not edit them by hand.

## CLI rules

The parser is `github.com/jessevdk/go-flags` through skit `config`, **not cobra**.
For CLI design, read the CLI skill (not installed as a skill):
`~/.claude/plugins/marketplaces/go-skills/cobra-viper/SKILL.md`. Take the design
advice, not the cobra or viper API.

- A command is an `xxxCommand` struct with `Execute([]string) error`, a field of
  `Opts` (`internal/cli/root.go`) with `command:` and `description:` tags. It only
  parses and prints; the work lives in other packages.
- Commands are words, at most two levels (`stend server stop`); long flags are
  kebab-case. A flag keeps the same name and meaning across commands.
- Precedence: flag, then environment (`STEND_*`; `./.env` never overrides it), then
  default.
- Descriptions start in lower case with a verb and have no final period; say the
  default. Use `long-description` for behavior that does not fit a line.
- Results go to stdout; progress and warnings (`[INFO]`, `[WARN]`) go to stderr.
  New code writes to an injected `io.Writer`, not `fmt.Println`. (`stend serve`
  logs JSON on stdout.)
- Exit 0 on success and `--help`, 1 on any failure; a program run for the user
  (`stend exec`) gives its own code (`exitCode`). Only `Execute` calls `os.Exit`.
- go-flags prints command errors: return them, do not print them too.
- **Do not break what exists**: output lines that scripts read (`SUITE: passed=N
  failed=M`), exit codes, flags, env variables and `/api/*` answers. Project test
  suites assert on them.
- Test through the command (`runStend` in `execute_test.go` for exit code, stdout
  and stderr). Options of `serve` and `server` are goldens; a change there is a
  change of contract.
- A new command or flag goes into `docs/commands.md` and the page of its subject;
  a new route into the module's API docs
  and `docs/API.md`.

## skit

stend is built on skit (`github.com/assanoff/skit`); use it and do not reimplement
it: `app`, `closer`, `dim` (start, cleanup, lazy dependencies); `config` (flags,
env, dotenv); `logger` (slog); `httpserver`, `rest`, `rest/router`, `middleware`
(HTTP); `dbx`, `dbx/pg`, `dbx/sqlite`, `migrate` (data); `broker`,
`broker/rabbitmq`; `worker`; `retry`. Check skit for a package before writing
infrastructure. Its docs are each package's `doc.go` and examples, readable in the
skit checkout (`~/code/personal/skit`), when present, or the module cache (the
version in `go.mod`). Never edit the skit checkout from a stend task; if skit lacks
something, say so in your report.

## Tests

Every change of behavior has a test; a bug fix has one that fails without the fix.
- Plain `testing`, no assertion libraries (skit uses `matryer/is`; stend does not).
  Table tests with `t.Run`; helpers call `t.Helper()`; messages say got and want.
- `t.Context()`, `t.TempDir()`, `t.Setenv()`. No sleeping to wait for a goroutine:
  use channels or `testing/synctest`.
- Use the fakes that exist: `script` (docker commands, `compose/driver_test.go`),
  `fakeDriver` and `testbed` (`internal/cli`). No mock generators.
- Goldens (`testdata/golden`): after an intended change rewrite them and read the
  diff. `-update` works only in these packages:

      go test ./internal/core ./internal/cli ./internal/ui/shell \
        ./internal/scaffold ./internal/environ/compose \
        $(go list ./internal/plugins/... | grep -v /templates) -update

| Command | What | When |
|---|---|---|
| `go test ./internal/x/...` | one package | while working |
| `make test` | all, `-race`, coverage; no Docker | before handing back |
| `make lint` | golangci-lint, `docker` tag included | before handing back |
| `make test-docker` | real stands | changes to `environ`, the sidecar, images, `up`/`down`/`suite` |

**Docker safety.** The machine runs stands that are not yours.
- Never stop, remove or change containers, volumes, networks or images you did not
  create. No `prune` of any kind, `stend prune` included.
- No `make build`: stands on this machine may use `build/`. Use `go build ./...`.
- A stend you run by hand, or a test, gets a temporary `STEND_HOME`.
- Never bind `127.0.0.1:7070` (the user's server); tests listen on port 0.

## Before handing work back

1. `go build ./...`, `make test`, `make lint` pass; `make test-docker` if the table
   says so, or say that you did not run it.
2. Audit your change: `go-audit -diff master` (or the base you were given; `-diff
   HEAD` for uncommitted work on master), `-tests` to include test files. Exit 1
   means findings, 2 a check failed. It prints the report path (`~/.go-style`);
   `-skip govulncheck` when offline.
3. Read the report by check. Fix vet, fix, staticcheck, nilaway, gopls, tidy and
   gofmt findings on your lines, or say why not. Its `golangci-lint` is stricter
   than `make lint` (unchecked `fmt.Fprint*` shows there); `gostyle` and `gosec`
   are advice: fix what points at a real problem.
4. Docs match the behavior (`docs/*.md`, `--help` text); 80-column rule.
5. Report: what changed, what you ran and its result, what you did not check, and
   every decision you made beyond the task.

## Git

The lead commits. Do not run `git add`, `commit`, `stash`, `checkout`, `switch`,
`reset`, `push` or any other command that changes git state, unless the task says
so. Reading (`status`, `diff`, `log`, `show`) is fine. When a task does ask for a
commit: name each file, start the subject with `feat:`, `fix:`, `perf:` and the
like (releases read it), and add no `Co-Authored-By` or other AI attribution.
