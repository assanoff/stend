// Stend runs end-to-end tests of an API service in a stand: the service, its
// database and broker, and stend itself as a sidecar, started by docker compose
// on this machine. In the stand the tests control and observe everything
// around the service: its upstream HTTP APIs, its database, its broker and its
// containers. Tests are [Hurl] files; stend runs the hurl binary, it does not
// replace it.
//
// stend has no authentication, runs any SQL and can exec into containers. It is
// a tool for local runs and CI: never expose it to an untrusted network.
//
// Usage:
//
//	stend [-C DIR] <command> [flags]
//
// stend <command> --help prints the flags of a command. -C DIR runs stend as if
// it was started in DIR: the project, ./.env and relative paths are looked up
// there.
//
// # Requirements
//
// stend needs Docker with compose 2.24 or later, and go install Go 1.27 or
// later. In a project hurl runs inside the stand, in the image of stend. On
// this machine stend also needs:
//
//   - hurl and hurlfmt on PATH for stend run and stend suite without a
//     manifest or with STEND_MANIFEST=0, and for stend scenario run;
//   - make for the remigrate and app env resets without a manifest;
//   - go for coverage reports, also in a project.
//
// # What is real and what is stubbed
//
// In a stand the service, its database and its broker are real: the containers
// of its compose files. The services it calls over HTTP are stubs in the mock
// server of stend. Strictly these are component tests of one service. stend
// calls them end-to-end tests in the everyday sense: they go from the API of
// the service to its database and queues.
//
// # Quick start
//
// In the repository of a service with a compose file:
//
//	stend init             # write .stend/stend.yaml and a smoke test
//	stend check            # list what is missing
//	stend up               # build the service, start the stand, print its addresses
//	stend suite --report   # run every suite inside the stand
//	stend down -v          # remove the stand, its volumes and its state
//
// stend test does up and suite at once, for the local loop (see Test).
//
// The example project is skit-x, https://github.com/assanoff/skit-x: a service
// with REST, gRPC, PostgreSQL and a webhook. Its stand is in .stend/, its tests
// in e2e/.
//
// # Projects
//
// A project is a directory with .stend/stend.yaml, the manifest of its stand.
// Commands look for that file upwards from the working directory. The tests
// live in one of two layouts. In the repository of the application, tests and
// code change together:
//
//	orders-api/
//	  .stend/stend.yaml         dir: e2e, source: .
//	  e2e/tests/  e2e/mocks/  e2e/scenarios/
//	  cmd/  internal/  docker-compose.yml
//
// In one repository of tests for many applications, each project names the
// sources of its application:
//
//	e2e/
//	  .stend/workspace.yaml     defaults of every project below
//	  orders-api/
//	    .stend/stend.yaml       source: { git: https://git.example.org/shop/orders-api.git }
//	    tests/  mocks/  scenarios/
//
// The files of .stend/:
//
//	stend.yaml       the manifest; in git
//	workspace.yaml   defaults of the projects below it; in git
//	compose.yml      the application init adds; read when compose.files lists it
//	Dockerfile       the image of an application built on this machine
//	Dockerfile.dockerignore   its build context: the binary alone
//	local.yaml       any key of the manifest, for this checkout only; not in git
//	state/           the stands that are up and the latest report; not in git
//
// stend init lists local.yaml and state/ in .stend/.gitignore. Later wins:
// workspace.yaml, stend.yaml, local.yaml. Maps merge by key, any other value is
// replaced, and null removes the value of an earlier file, as build: null in
// local.yaml. An unknown key is an error. Paths are relative to the project
// directory, also those in workspace.yaml. stend reads only the files of
// .stend/ that belong to the user it runs as, or to root, and takes a symbolic
// link there for two files, the link and the file it leads to. A .stend/ or
// file of another user in a directory anyone can write to that has the sticky
// bit, as /tmp, /var/tmp and /dev/shm, is passed over with a warning: anyone
// could have put it there, and it must not stop the projects below. Anywhere
// else, as in a checkout another user shares, stend stops with an error that
// names the file and its owner, as git does with a repository of another user.
// To read it anyway, list the directory that holds the .stend/ in
// STEND_SAFE_DIRS, absolute paths joined by : (* for all but those in /tmp and
// the like, which must be named); suite, run, report and coverage also test the
// project without the manifest with STEND_MANIFEST=0.
//
// # Manifest
//
//	version: 1                       # of this format, not of stend; default 1
//	project: orders-api              # [a-z0-9][a-z0-9-]*; see Stands
//	dir: e2e                         # holds tests/, mocks/, scenarios/; default .
//	source: .                        # the sources: a path or { git: <url> }
//	env_files: [.env]                # for ${VAR} here and in the compose files
//	build:                           # optional, see Build
//	  run:
//	    - go build -trimpath ${STEND_COVER_FLAGS} -o bin/orders-api ./cmd/orders-api
//	  env: { GOOS: linux, CGO_ENABLED: "0" }
//	compose:
//	  files: [docker-compose.yml]    # default: the files compose finds itself
//	  env: { DOCKERFILE: Dockerfile.local }   # variables of the compose files
//	app:
//	  service: app                   # the service of the application
//	  port: 8080                     # its port inside the stand
//	  health: /health                # optional: a path on port that answers 2xx
//	stend:                           # the sidecar; all optional
//	  service: stend                 # when the compose files describe it, only port is read
//	  port: 8081                     # API and UI
//	  image: ghcr.io/assanoff/stend:1.4.0   # default: the release of this binary
//	  aliases: [payments]            # names of the stubbed services
//	  docker: false                  # true mounts the Docker socket for /api/docker
//	  postgres: { DB_HOST: postgres, DB_USER: orders, DB_PASS: "${DB_PASS}", DB_NAME: orders }
//	  rabbitmq: { EVENTSOURCE_HOST: rabbitmq }
//	  centrifugo:
//	    CENTRIFUGO_WS_URL: ws://centrifugo:8000/connection/websocket
//	    CENTRIFUGO_TOKEN_SECRET: ${CENTRIFUGO_SECRET}
//	    CENTRIFUGO_SUBSCRIPTION_SECRET: ${CENTRIFUGO_SECRET}
//	  consumers: [{ name: orders, exchange: orders, queue: stend.orders }]
//	vars: { host: "app:8080", stend_host: "localhost:8081" }   # hurl variables
//	reset:
//	  remigrate:                     # the remigrate reset of suite.conf
//	    - { service: app, run: orders-api migrate reset }
//	coverage: { packages: ./..., dir: /covdata }   # optional, see Coverage
//	report: .stend/state/report      # the latest report, a directory of its own; the default
//	parallel: 4                      # copies of the stand stend test uses, 1 to 8; default 1
//
// version is the version of the format of the manifest: it changes only when an
// older stend would misread a manifest, not with every release. This stend knows
// version 1, which a manifest without the key has. A manifest of a newer version
// is an error that says to update stend.
//
// project, app.service and app.port are required. stend check lists every
// problem of the manifest. stend config prints every value with the file and
// line it comes from, secrets hidden.
//
// ${VAR} and ${VAR:-default} take the variable from the environment, else from
// env_files, where a later file wins. An unset variable without a default is
// an error, and $$ is a $. So a secret stays in .env and the manifest names
// it. ${VAR} expands only in strings: app.port: ${PORT} is an error. build.run
// and the run of reset.remigrate are left as written: a shell runs them.
// compose.env wins over the environment and env_files. Without env_files
// compose reads no .env either.
//
// Every file of env_files must exist. stend init lists .env when there is one,
// and git often ignores it: a fresh clone needs its own .env, or env_files: []
// in local.yaml. The ./.env that every command loads (see Serve) is not part
// of that environment: the stands get the environment stend started with.
//
// report is a directory of its own: every report replaces what it finds there,
// so it may not hold the project, dir or the state of the stands.
//
// stend.postgres, stend.rabbitmq, stend.centrifugo and stend.consumers are the
// config files of the modules of the sidecar, with the keys of Modules below.
// DB_PORT defaults to 5432, EVENTSOURCE_PORT to 5672, EVENTSOURCE_USER and
// EVENTSOURCE_PASSWORD to guest.
//
// vars are the variables of the hurl files. hurl runs inside the stand, so they
// are addresses inside it: the service and port of the compose files, and
// localhost:<stend.port> for stend itself. They win over vars.env of a suite,
// and the runs started in the UI of a sidecar stend adds get them too. The application
// reaches the mock engine at http://<alias>:8080 for every name of
// stend.aliases, and at http://<stend.service>:8080.
//
// app.health is a path on app.port. stend up waits until it answers 2xx and
// every healthcheck of the compose files passes, two minutes at most. stend
// asks it from this machine, so the compose files publish app.port; stend open
// app needs that too. A service whose probes are on another port uses a
// healthcheck in its compose file instead of app.health.
//
// # Sources
//
// The sources are the directory of the application: build.run runs there, and
// the compose files get it as STEND_SOURCE. The first that applies:
//
//  1. --source DIR of stend up, stend test and stend check;
//  2. source in .stend/local.yaml;
//  3. sources.<project> in ~/.stend/config.yaml;
//  4. a path in stend.yaml or workspace.yaml;
//  5. for { git: <url> }, <sources_dir>/<name of the repository>.
//
// ~/.stend/config.yaml holds the paths of this machine, and STEND_HOME
// replaces ~/.stend:
//
//	sources_dir: ~/src                 # { git: .../orders-api.git } is ~/src/orders-api
//	sources:
//	  billing: ~/src/billing-service
//
// Without a directory for the sources, stend up and stend test stop before
// compose runs, with the problem that stend check shows, when source is a git
// URL, when there is a build.run, or when a compose file requires them with
// ${STEND_SOURCE:?message}.
//
// stend does not clone: clone the repository into sources_dir yourself. A
// compose file outside the sources, as in a repository of tests, builds the
// application with build: { context: ${STEND_SOURCE:-.} }.
//
// # Build
//
// Without build.run compose builds the images from their Dockerfiles. With it,
// stend up first runs each command with sh -e in the sources, on this machine
// with its warm Go cache, and the Dockerfile only copies the binary. The
// commands get the variables of env_files, the environment and build.env, and:
//
//   - STEND_SOURCE, the directory of the sources;
//   - STEND_COVER_FLAGS: -cover -coverpkg=<coverage.packages> when the stand
//     runs with coverage, else empty;
//   - GOARCH, that of the Docker server, unless it is set.
//
// stend init writes build.run and .stend/Dockerfile for a Go module with
// exactly one cmd/<name>, when it adds the application itself, and
// .stend/Dockerfile.dockerignore: the build context is the binary alone,
// whatever the .dockerignore of the sources says. With the main
// package anywhere else, at the root of the module for example, write
// build.run yourself:
//
//	build:
//	  run: ["go build -trimpath ${STEND_COVER_FLAGS} -o bin/skit-x ."]
//	  env: { GOOS: linux, CGO_ENABLED: "0" }
//
// # Stands
//
// stend up builds the application, writes the files of the stand into
// .stend/state/envs/default/, runs docker compose build and up -d, waits for
// the application and the sidecar, and prints the addresses. On a stand that is
// up it builds again, and compose recreates only what changed: the database
// and the broker stay warm. stend up remembers its --source, --fixed-ports and
// --no-cover in the state of the stand, and the other commands of the stand use
// them until the next up.
//
// The compose project of the stand is stend-<project>. A stack the project
// starts by hand with docker compose is another compose project, <project>,
// with its own containers and volumes. stend refuses a compose project with
// containers it did not start, which lack the label stend.io/managed.
//
// The compose files stay as they are; stend adds an override:
//
//   - every published port moves to an ephemeral port of 127.0.0.1;
//     stend up --fixed-ports keeps them;
//   - a fixed container name is dropped, unless it starts with the compose
//     project, and stays a network alias of its service;
//   - fixed names of networks and volumes are dropped the same way, except
//     external ones;
//   - an image a service builds gets the tag of the stand, <image>:<compose
//     project>, so a copy does not run the build of another;
//   - every service gets the label stend.io/managed=true.
//
// Ephemeral ports change whenever a container restarts, also when stend suite
// restarts the application for coverage. stend ps prints the current ones, and
// stend open looks them up when it is called.
//
// stend restart restarts the container of the application, or of the service
// it names, waits until it is ready as up does, and prints the addresses. It
// builds nothing and keeps the data and the environment of the container; the
// services it depends on do not run again. stend remigrate does the remigrate
// reset of suite.conf (see Suites) once, by hand: stend suite does it before
// each suite that asks for it.
//
// When the compose files have no service stend.service, stend adds the sidecar.
// It mounts tests/, mocks/ and scenarios/ of dir at /opt/stend, gets the config
// files of its modules from the manifest, joins the networks of the application
// that are not external with stend.aliases and starts with the mocks of
// mocks/mocks.yml. The application starts after it. stend run and stend suite
// take only files of those three directories. An application with network_mode
// or only external networks needs a sidecar in its compose files, and
// stend.port cannot be 8080, the port of the mock engine.
//
// A sidecar described in the compose files is used as it is. stend suite and
// stend run exec sh and hurl in it, in /opt/stend, so it runs the image of
// stend, mounts tests/ of dir at /opt/stend/tests and publishes stend.port. Its
// config files and the vars of the runs of its UI, as HURL_VAR_<name>, are its
// own:
//
//	services:
//	  stend:
//	    image: ghcr.io/assanoff/stend:1.4.0
//	    ports: ["8081"]
//	    environment:
//	      HURL_VAR_host: app:8080
//	      HURL_VAR_stend_host: localhost:8081
//	    volumes:
//	      - ./e2e/tests:/opt/stend/tests
//	      - ./e2e/mocks:/opt/stend/mocks
//	      - ./postgres.env:/opt/stend/postgres.env:ro
//
// The image of the sidecar is stend.image, else ghcr.io/assanoff/stend at the
// version of this binary. A stend built from a checkout is not a release and
// has no image: build one, and name it in .stend/local.yaml, or write
// stend.image as ${STEND_IMAGE:-} so a release takes its own image and a
// checkout names its build in STEND_IMAGE. From the stend repository:
//
//	GOOS=linux CGO_ENABLED=0 go build -o build/stend ./cmd/stend
//	docker build -f Dockerfile.local -t stend-dev .
//
// Only up and test, and a suite that recreates the application, need the
// sources of the application. ps, logs, exec, restart, remigrate, open and down
// also work when compose files that require STEND_SOURCE do not get it on this
// machine.
//
// stend down removes the stand with the services of every compose profile, also
// those that COMPOSE_PROFILES turned on for stend up alone, and with it the
// copies stend test --parallel added to it: default--2, default--3 and so on,
// or b--2 with --name b. It knows them by their directories in
// .stend/state/envs/ of the project, not by the names Docker has, and leaves a
// copy that another checkout started alone, with a warning. --name default--2
// removes that copy alone. Other copies, as those of stend up --name, need a
// stend down --name of their own.
//
// stend down -v removes the volumes and the state of a stand too. The latest report
// of the default stand stays. stend prune removes the stands of this machine
// whose project directory is gone, after a yes. It touches only compose
// projects all of whose containers carry stend.io/managed, and leaves a held
// stand alone (see Hold); when stend.db exists but cannot be read, of a newer
// stend for one, it refuses to run, since it cannot tell which stands are
// held. Neither removes the images compose built for a stand; they are listed
// by
//
//	docker image ls --filter label=com.docker.compose.project=stend-<project>
//
// and those of a copy N by stend-<project>_<N>.
//
// # Copies
//
// stend up --name N starts a copy of the stand, which runs beside the others:
// compose project stend-<project>_<N>, state and report in
// .stend/state/envs/<N>/. down, logs, exec, restart, remigrate, open, suite,
// run, report, coverage, mocks, db and publish take --name too. Two checkouts
// of one project give their stands the same name: the second one needs a
// --name too.
//
// Bring copies of one checkout up one after the other: the build.run of each
// writes into the same sources (stend test --parallel does so itself). Their suites can then run at the same time,
// each with its own database and mock history. A network with a fixed ipam
// subnet cannot have two copies: Docker refuses the overlapping pool. A
// directory of this machine that a service other than the application mounts
// writable is shared by every copy, as two databases on one data directory:
// stend up --name warns about it; give the service a named volume.
//
// Two checkouts of one project share the default stand name. up, down, logs,
// exec, restart, remigrate and open refuse a stand started from another
// directory and suggest --name.
//
// # Init
//
// stend init writes .stend/ for the project in the working directory. What it
// could not find out it prints, and leaves as TODO comments in the files. It
// never overwrites a file, and stops when there is a manifest here or above.
//
//   - dir is . when tests/ already holds hurl files or with --source, else
//     e2e. An e2e/ without tests/ belongs to another tool: init stops, and
//     --dir names another directory.
//   - It reads the compose files with docker compose config, so it needs
//     Docker. The application is the only service with build, else --app
//     names it. An --app the compose files lack is added in .stend/compose.yml,
//     and so is the application of a project without compose files.
//   - app.port is the first port of the application. stend.postgres and
//     stend.rabbitmq come from the services with the images postgres and
//     rabbitmq; a password taken from a variable stays a variable.
//   - A Go module with exactly one cmd/<name> gets build.run,
//     .stend/Dockerfile and .stend/Dockerfile.dockerignore, when init adds
//     the application itself. --app is a service name of compose.
//   - Without hurl files in tests/ it writes a smoke test,
//     tests/01.smoke/01.app.hurl.
//
// For a repository of tests of many applications, stend init --workspace
// writes .stend/workspace.yaml in its root. Then run stend init --source <git
// URL> in the directory of each project.
//
// # Ports
//
// stend listens on two ports:
//
//   - 8080, the mock engine. Point the upstream URLs of the service at
//     http://<stend-host>:8080. The port is fixed.
//   - 8081, the API and the UI (--port, STEND_PORT). Tests call /api/<module>
//     on it.
//
// A stand publishes only the API port, on an ephemeral port of 127.0.0.1.
//
// # Modules
//
// Every module mounts its routes under /api/<module> on the API port. The config
// files of the modules are read from the working directory of stend serve
// (/opt/stend in the image); the sidecar stend adds to a stand gets them from
// the manifest. A missing file turns its module off, an incomplete one turns it
// off with a warning in the log. A variable already set in the environment wins over the
// same key in a file.
//
//   - Mock server, /api/mockserver: always on.
//   - Hurl runner and scenario builder, /api/hurl and /api/scenario: always on.
//   - Querier, /api/querier: postgres.env is present and complete.
//   - Publisher, /api/publisher: rabbitmq.env is present and complete.
//   - Consumer, /api/consumer: rabbitmq.env plus consumer-config.yml with at
//     least one consumer.
//   - WebSocket, /api/websocket: centrifugo.env is present and complete.
//   - Docker, /api/docker: STEND_DOCKER_PROJECT is set and the Docker socket
//     exists.
//
// postgres.env (the connection does not use TLS):
//
//	DB_HOST=localhost
//	DB_PORT=5432
//	DB_USER=postgres
//	DB_PASS=postgres
//	DB_NAME=testdb
//
// rabbitmq.env, shared by the publisher and the consumer:
//
//	EVENTSOURCE_HOST=localhost
//	EVENTSOURCE_PORT=5672
//	EVENTSOURCE_USER=guest
//	EVENTSOURCE_PASSWORD=guest
//
// The publisher does not declare exchanges: the exchange must already exist.
// amq.default is the default exchange, so the message goes to the queue named by
// the routing key.
//
// consumer-config.yml:
//
//	consumers:
//	  - name: orders              # key in /api/consumer/*; default "<exchange>:<queue>"
//	    exchange: orders          # default "exchange"
//	    exchange_type: topic      # default "direct"
//	    routing_key: order.#      # default "routing.key"
//	    queue: stend.orders       # default "queue"
//
// Each consumer declares a durable exchange and a durable queue bound with the
// routing key, keeps the last 1000 messages in memory and acknowledges all it
// receives. Give it a queue of its own, so it does not take the messages of the
// service's queues.
//
// centrifugo.env:
//
//	CENTRIFUGO_WS_URL=ws://localhost:9000/connection/websocket
//	CENTRIFUGO_TOKEN_SECRET=secret          # HMAC secret of connection tokens
//	CENTRIFUGO_SUBSCRIPTION_SECRET=secret   # HMAC secret of subscription tokens
//
// Docker: set STEND_DOCKER_PROJECT to the compose project name and mount the
// Docker socket (STEND_DOCKER_SOCKET, default /var/run/docker.sock). stend sees
// only the containers labelled com.docker.compose.project=<STEND_DOCKER_PROJECT>.
// In a stand stend.docker: true does both.
//
// The HTTP API of the modules is in docs/API.md of the repository and at
// /api/docs on a running stend.
//
// # Serve
//
// stend serve starts the server. A flag wins over the environment, the
// environment over a .env file in the working directory (every command loads
// it), and that over the default.
//
//	--port           STEND_PORT           8081       API and UI port
//	--log-level      STEND_LOG_LEVEL      info       debug, info, warn, error
//	--workspace      STEND_WORKSPACE      work dir   root of the tests of the UI
//	--mocks-dir      STEND_MOCKS_DIR      sessions   where mock sessions are kept
//	--initial-mocks  STEND_INITIAL_MOCKS             YAML mocks loaded at startup
//
// HURL_VAR_<name> is passed as --variable <name>=<value> to the runs started from
// the UI, on top of vars.env.
//
// Mock sessions and their history survive restarts. STEND_INITIAL_MOCKS is loaded
// only when the current session has no mocks. Mocks edited in the UI are written
// back to that file, so it can live in git next to the tests; mocks added through
// /api/mockserver/api/* stay in memory. stend mocks load goes through the UI's
// endpoint, so the mocks it loads are written to that file too.
//
// # Test
//
//	stend test [DIR] [--name N] [--source DIR] [--report] [-v] [--no-build]
//	           [--parallel N]
//
// stend test is the local loop of a project: stend up, then stend suite, with
// the same output, run of the history and exit code as stend suite. DIR means
// the same as -C DIR: the project, ./.env and relative paths are looked up
// there; with -C a relative DIR starts in the directory of -C. The project
// needs .stend/stend.yaml: without one, or with STEND_MANIFEST=0, stend test
// fails; stend init writes a manifest, and stend suite tests a stend that
// runs.
//
// A stand that is not up starts as stend up starts it. One that is up is built
// again, so that a change of the code is never left untested: build.run and
// compose build reuse their caches, and compose recreates only what changed,
// so the database and the broker stay warm. It keeps the --source,
// --fixed-ports and --no-cover of the last stend up; --source of stend test,
// the same flag as that of stend up, replaces the first. --no-build tests a stand
// whose application and sidecar run as it is, which is faster, and tests the
// build it has: stend up, or stend test without it, rebuilds after a change.
// The run is recorded before the stand is touched, so a stand on which another
// recorded run is running is refused, not rebuilt under it.
//
// The HTML report and the coverage report, which restarts the application (see
// Coverage), are made only with --report. At the end stend test prints the
// addresses of the stand, which stays up, and the stend down that removes it.
//
// --parallel N, or parallel: N in the manifest, which the flag overrides,
// spreads the suites over N copies of the stand, 8 at most, each with the
// memory of a stand. Without either there is one stand and no copies. The
// stand of the run is the first copy; the others are the named copies
// default--2, default--3 and so on, or b--2 with --name b (see Copies). A free
// copy takes the next suite and runs it whole, with its resets and matrix;
// there are never more copies than suites. The suites that took longest in the
// last run of the project in the history that passed or failed go first, after
// those that run does not know; without such a run the order is that of stend
// suite. A suite that needs what another suite left behind does not fit such a
// run.
//
// build.run runs once: the first copy starts as above, then the others start
// together, with its sources and coverage and with ephemeral ports. compose
// build runs for each of them and takes the images from its cache. With
// --no-build the copies that run stay as they are, and one that does not is
// still built. Suites start when every copy is up.
//
// A parallel run is one run of the history, on the first stand, and ends with
// one SUITE line and the exit code of the whole run. Every line of a copy
// starts with its name, [default--2]. The Hurl page of a copy shows the files
// that copy ran. An error that is not a failed file, as of a reset or of a
// copy that does not come up, and Ctrl-C stop all copies. The copies stay up
// and warm for the next run; stend test prints the stend down of each, and the
// one of the first stand, which removes them all (see Stands).
//
// --report leaves one report of a parallel run, in the report directory of the
// first stand, with the files and the last lines of a run on one stand. Its
// report.json, index.html and junit.xml list the files in the order of stend
// suite, whichever copy ran them and when, so that the reports of two runs
// compare.
// Every copy restarts its application, and their counters add up to one
// coverage report; when one of them does not write its counters, there is a
// warning and no coverage report. After an error the report has the files that
// ran.
//
// # Suites
//
// The CLI and the UI find suites the same way, in tests/ of dir:
//
//	tests/
//	  suite.list              optional: suites to run, in order, one per line
//	  .suiteignore            optional: suites to skip, unless suite.list exists
//	  01.orders/
//	    vars.env              optional: hurl --variables-file of every file of the suite
//	    suite.conf            optional: resets and matrix
//	    doc.md                optional: a description shown in the UI
//	    suite.json            optional: the case of the suite
//	    01.create.hurl        files run one by one, in name order
//	    01.create.json        optional: the case of 01.create.hurl
//	mocks/mocks.yml           optional: the mocks the sidecar starts with
//	scenarios/
//	  checkout.scenario.yaml
//
// A suite is any directory under tests/ with *.hurl files; the NN. prefix only
// fixes the order. Each file runs as
//
//	hurl --test --jobs 1 <file> --variables-file vars.env --variable <name>=<value>...
//
// The variables are vars of the manifest, then the values of the matrix. In a
// stand hurl runs inside the sidecar. stend_host is a convention for the address
// of the API port; stend does not set it.
//
// If <workspace>/tests holds suites, the workspace is one service. Otherwise
// every subdirectory whose tests/ holds suites is a service, and the UI lets you
// pick one.
//
// suite.conf:
//
//	before  = truncate:orders,order_items   # reset before the suite (default: remigrate)
//	between = none                          # reset between files (default: none)
//	env     = FEATURE_X                     # matrix keys that are environment of the service
//
//	[matrix]
//	locale    = en, de                      # one pass per combination
//	FEATURE_X = off, on
//
// The resets of before and between:
//
//   - none: nothing.
//   - truncate:t1,t2: TRUNCATE t1, t2 CASCADE through the querier.
//   - truncate-restart:t1,t2: the same with RESTART IDENTITY.
//   - remigrate: each step of reset.remigrate, run with sh -e in its service;
//     without a manifest, make -C <project> remigrate.
//
// Without suite.conf a suite uses before = remigrate; an unknown reset falls
// back to remigrate with a warning. With a manifest, a suite that needs
// remigrate without reset.remigrate is an error before anything runs.
//
// "" is the empty value: FEATURE_X = "", on runs once with FEATURE_X set to the
// empty string. A value left out, as in FEATURE_X = or after a trailing comma,
// is none, and a key without values is not in the matrix.
//
// Matrix: every combination, 64 at most, runs the suite once. Before a
// combination of keys listed in env, stend suite recreates the application with
// that environment, and with its own again after the suite. Without a manifest
// it runs make -C <project> app-env-set ENV="FEATURE_X=on" and app-env-reset
// for that. The UI runner skips such keys with a warning.
//
// # Waiting for results
//
// A result that comes later, such as a row a worker writes or a webhook sent
// after a commit, is awaited with hurl's retry on the entry that checks it, not
// with a fixed pause such as /api/sleep. The entry runs again until its asserts
// pass, so the test waits only as long as needed:
//
//	GET http://{{stend_host}}/api/mockserver/api/history
//	[Options]
//	retry: 20
//	retry-interval: 500ms
//	[Query]
//	path: ^/hooks/order-paid$
//	HTTP 200
//	[Asserts]
//	jsonpath "$" count == 1
//
// A fixed pause is still needed to show that something did not happen, or that
// a TTL expired.
//
// # Test cases
//
// A test can have a case: <name>.json beside <name>.hurl, saying what the test
// checks in words a reader who has never seen the API can follow. The hurl file
// is how; the case is what. A suite can have one too, suite.json in its
// directory: the suite is a feature, its tests are its scenarios. Runs never
// read the cases; the UI shows and edits them.
//
//	{
//	  "name": "order-paid-once",
//	  "context": "A customer has a cart of two items.",
//	  "steps": [
//	    "The customer places the order. The order is paid.",
//	    "The customer places it again. No second payment is taken."
//	  ],
//	  "proof": "* On success\n** One payment per order\n* If unsuccessful\n** Two payments"
//	}
//
// The fields:
//
//   - steps: what a user or another service does and what they see then, in the
//     words of the domain: no paths, methods, status codes or table names.
//   - context: what exists before the steps and the rules that matter; Markdown.
//   - proof: what shows success and what shows failure, as * lines with **
//     lines under them; the UI marks the success line green and the failure
//     line red.
//   - name: the file name without its number when absent.
//
// In the case of a suite, context says what the feature is for and what its
// tests share, steps are its scenarios, about one per test, and proof says what
// shows the feature works.
//
// # Scenarios
//
// A scenario, scenarios/*.scenario.yaml of dir, chains tests and inline Hurl
// into one .hurl file, so captures flow from step to step:
//
//	name: checkout
//	description: Create an order and pay for it
//	vars:
//	  host: localhost:8080
//	  stend_host: localhost:8081
//	steps:
//	  - name: create order
//	    ref: tests/01.orders/01.create.hurl    # from the service directory
//	  - name: pay
//	    hurl: |
//	      POST http://{{host}}/v1/orders/{{order_id}}/pay
//	      HTTP 200
//
// # Commands
//
// The commands of a stand, but init and prune, need its project, found from
// the working directory or -C DIR. init writes a project; prune looks at every
// stand of this machine. down, logs, exec, restart, remigrate and open take
// --name N for a copy.
//
//	init [--dir D] [--source DIR|URL] [--app SERVICE] [--workspace]
//	                               write .stend/ of a project, see Init
//	check [--source DIR]           every problem of the manifest, Docker and
//	                               compose, the sources and the services
//	config                         the values of the manifest with their files
//	up [--name N] [--source DIR] [--fixed-ports] [--no-cover]
//	                               build and start the stand, print its addresses
//	down [-v]                      stop and remove it with its parallel copies;
//	                               -v also their volumes and state
//	ps [--json]                    the stands with their addresses; in a workspace
//	                               root, those of all its projects
//	logs [-f] [-n N] [SERVICE]     the log of the stand or of one service
//	exec SERVICE -- CMD [ARG...]   run a command in a service, exit with its code
//	restart [SERVICE]              restart the application or one service, wait
//	                               until it is ready, print the addresses
//	remigrate                      recreate the database: the remigrate reset of
//	                               suite.conf; without a manifest, make remigrate
//	open [app|report|coverage]     open the UI, the application or a report
//	prune [-y]                     remove the stands whose project directory is gone
//
// stend ps --json prints an array for scripts, [] when nothing is up. A stand
// has the fields
//
//	id        the compose project, stend-<project> or stend-<project>_<name>
//	name      the name of the copy, "" for the default stand
//	project   the project of the manifest
//	dir       the directory of the project
//	ui, app   the URLs of the sidecar (UI and API) and of the application, "" when
//	          they do not run or publish no port
//	services  the services that have a container: name, state, health ("" without
//	          a health check), exit_code and ports, each with port (in the
//	          container), protocol and addr (host:port on this machine)
//
// as in stend ps --json | jq -r '.[] | select(.name == "") | .ui'.
//
// The local loop of a project, see Test:
//
//	test [DIR] [--name N] [--source DIR] [--report] [-v] [--no-build]
//	     [--parallel N]
//	                               up, or rebuild what changed, then suite
//
// The commands of runs and reports work with a stand or without one:
//
//	run <suite|dir|file.hurl>      run on the current state, without resets
//	suite                          run every suite of the project with resets,
//	                               matrix and app env; stend run runs a part
//	report open                    open the latest HTML report
//	coverage report [--src DIR]    build a coverage report
//	coverage open                  open the coverage report
//
// In a project they take --name N, run hurl in the sidecar of the stand and
// use the report of the stand. stend run looks a suite or a file up in the
// working directory, then in dir and in tests/ of dir. STEND_MANIFEST=0 makes
// them ignore the manifest, to compare both ways during a migration.
//
// The commands of the history work on ~/.stend/ of this machine from any
// directory, with or without stend server running: they write the history
// themselves, and the agent takes a queued run when it starts. See History,
// Server, Agent and Hold.
//
//	runs list [--project P] [--limit N] [--all]
//	                               the runs, newest first
//	runs show <id>                 a run: inputs, results by suite, files
//	rerun <id> [--addr HOST:PORT]  queue a run that repeats it, for the agent
//	cancel <id>                    cancel a run, or ask the agent to
//	env hold <stand> [--for D] [--release]
//	                               hold a stand off the agent, or release it
//	project add [dir]              add the project of a directory to the pages
//	project list                   the projects of the history
//	project rm <name>              hide a project; its runs stay
//	server [--agent] [--addr HOST:PORT] [--workers N]
//	       [--hold-on-failure D] [--retention D]
//	                               the history in a browser; --agent also
//	                               executes the queue
//
// An <id> may be the start of the id of a run, in any case, when no other
// run starts so.
//
// The client commands mocks, db and publish talk to a running stend: the one at
// --url or STEND_URL; without them, in a project, the sidecar of its stand,
// which has to be up, or of its copy with --name N; without a manifest, or with
// STEND_MANIFEST=0, the one at http://localhost:8081. stend suite without a
// manifest talks to --url, STEND_URL or http://localhost:8081, for its truncate
// resets and its live progress; with one it talks to the sidecar and ignores
// --url. stend scenario run runs hurl on this machine.
//
//	serve                          start stend in a stand, its sidecar
//	mocks list                     print the mocks of the current session
//	mocks load [--reset] <file>    add mocks from a YAML or JSON file
//	mocks reset [--force]          reset the sessions; --force drops locked mocks
//	db query <sql>                 read-only SQL, prints the rows as JSON
//	db exec <sql>                  SQL that changes data, prints rows_affected
//	db truncate t1,t2              TRUNCATE ... CASCADE; --restart-identity
//	db insert <json>               a structured insert
//	db update <json>               a structured update
//	publish -e <exchange> -k <routing key> -p <json|@file>
//	                               publish a message
//	scenario compile <file>        compile a scenario to .hurl and vars.env
//	scenario run <file>            compile and run a scenario
//	scenario import <file.hurl>    a one-step scenario from a .hurl file
//	version                        print the version
//
// Every command exits non-zero on failure. stend suite prints SUITE: passed=N
// failed=M and stops on Ctrl-C; the stend it talks to shows the run live on its
// Hurl page.
//
// # UI
//
// The UI on the API port has the mock server (history, mocks, flow), the
// querier, the Hurl runner and editor (suites, cases, live runs, reports), the
// scenario builder and the API reference. It is rendered on the server with all
// its assets embedded and works offline. stend open opens the UI of a stand.
//
// The Hurl page shows every run live, started in the UI or by stend suite. Its
// report pages serve the latest run: the UI writes its report to report/ in the
// container, and stend suite to the report of the stand, which the sidecar
// mounts read-only at host-report/. Without a manifest the project mounts its
// report/ there itself. The runs before the latest are in the history, on the
// pages of stend server (see Server).
//
// # Report
//
// With --report stend suite, stend test and stend run leave three forms of
// one report in the report directory (report of the manifest, or report/
// without one), those of hurl:
//
//	index.html     the page of the run, with the requests and responses in store/
//	report.json    the same for programs
//	junit.xml      JUnit, for CI systems, as artifacts:reports:junit of GitLab
//
// junit.xml has a testsuite for every suite, tests/01.orders, and in it a
// testcase for every run of a file, with its time and its failure or error as
// hurl words it. The name of a testcase is the path of the file, and the matrix
// variant when the suite has one: tests/01.orders/01.create.hurl [locale=en].
// hurl reports nothing of a file it cannot parse: such a file fails the run,
// but it is in none of the three.
//
// In a stand the report comes to this machine at the end of the run, also after
// an error or a Ctrl-C, with the files that ran. A copy that fails is tried
// again, three times in all, each a [WARN]. When a run that ran all its files
// still has no report, it prints its SUITE line and no link to a report, and
// exits non-zero; the history keeps it passed or failed, as its files went, with
// the error of the report. A parallel run then leaves the report of the other
// copies, with its link. Without a manifest every run adds to the report that is
// there: remove report/ to start a new one.
//
// # Coverage
//
// stend shows which code of the service the tests ran. In a project it is the
// key coverage. build.run builds the application with ${STEND_COVER_FLAGS}, and
// the application writes its counters to coverage.dir (default /covdata), a
// directory of the state of the stand. After the run stend suite stops and
// starts the application, so Go writes the counters, and builds the report into
// coverage/ of the report; stend test does it only with --report, for all the
// copies of a parallel run together. When stend up builds another binary, it
// drops the counters of the one before. stend up --no-cover starts a stand without
// coverage. An application built by its own Dockerfile needs go build -cover
// there.
//
// Without a manifest:
//
//  1. Build the service with go build -cover and run it with GOCOVERDIR set to
//     a directory (stend reads report/coverage/data by default).
//  2. Run the tests, then stop the service gracefully: Go writes the counters
//     when the process exits.
//  3. Build the report and open it.
//
// For a service in ../orders-api:
//
//	stend coverage report --src ../orders-api [--data report/coverage/data] [--out report/coverage]
//	stend coverage open
//
// The report is an index of files with their percentages, plus the
// coverage-go.html of Go. It has the packages built into the application: one
// in the sources that cannot be built, for a module this machine lacks, does
// not matter. A package of the application that the sources no longer have is
// left out with a warning.
//
// # History
//
// Every stend suite records its run in the history of this machine, in
// ~/.stend/ (STEND_HOME moves it): with a manifest or without one, whether
// stend server runs or not. stend run records nothing.
//
//	~/.stend/
//	  config.yaml      the paths of this machine, see Sources
//	  stend.db         projects, runs, their results and stands (SQLite)
//	  stend.lock       taken while a new stend migrates stend.db
//	  runs/<id>/
//	    report/        a copy of the report of the run, with --report
//	    coverage/      a copy of its coverage report, when it built one
//	    log.txt        the output of the children of the agent, for its runs
//
// A run keeps its project and directory, its stand and copy name with a
// manifest, the git revision of the sources and whether tracked files had
// changes, the version of stend, and the result of every file in every
// matrix variant. The id of the run is the one the Hurl page of its stend
// shows. The files are copied when the run ends, after its coverage report.
// Without a manifest hurl adds to the report/ of the project, so the copy
// may hold earlier runs too; stend runs show says so. Without a manifest a
// project is named after its directory, and its runs join the project of
// that name; they do not change the directory of a project with a manifest.
//
// Recording prints nothing. When the history cannot be written, stend suite
// prints one line, [WARN] history: ...; the run goes on unrecorded, with the
// same output and exit code. When a write fails once the run has started,
// stend suite still records how the run ended. STEND_HISTORY=0 stops stend
// suite from recording its runs: a CI job without a server sets it, since
// its history would go with the job. A value that is not a boolean warns
// and turns recording off too. The other commands of the history still
// work. Many processes write the history at once: stend suite runs in
// parallel, the children of the agent, the server. A stend.db of a newer
// stend is refused.
//
// With a manifest stend suite refuses a stand on which another run is
// running, of the agent or of another terminal, and names it: wait for it,
// or test a copy with --name. Only recorded runs are checked: without a
// manifest, with STEND_HISTORY=0 or with a history that cannot be written,
// nothing is, and two terminals may run on one stand.
//
// The states of a run:
//
//	queued       waits for the agent: stend rerun or the Rerun button
//	running      a process executes it: stend suite, or the agent
//	passed       every file passed
//	failed       a file failed
//	aborted      an error stopped it: no suites, a stand that is not up,
//	             Ctrl-C, a child of the agent that ended before the run
//	canceled     stend cancel or the Cancel button stopped it
//	interrupted  its process went away
//
// The process that executes a run renews its heartbeat every 10 seconds. A
// running run whose heartbeat is older than 60 seconds is interrupted by
// whoever notices first: a command of the history, stend server, its pages
// or its agent. stend server never interrupts the runs its own agent
// executes, and the agent renews their heartbeat before it looks for stale
// runs: a machine that wakes from sleep keeps them.
//
// stend runs list prints the newest 20 runs (--limit N, --all for every
// one, --project P for one project): id, project and copy, status, passed
// and failed files, start and duration. A queued run on a held stand is
// waiting: held until <time>. stend runs show prints the inputs of a run,
// its results by suite with the failed files first, and the paths of its
// report, coverage report and log.
//
// stend server removes runs/<id>/ of the runs that ended more than
// --retention ago, at start and then every 24 hours; the runs and their
// results stay in stend.db. Nothing else removes them.
//
// # Server
//
// stend server is the server of the history of this machine: its projects,
// runs and stands in a browser at http://127.0.0.1:7070/, and its JSON API,
// in docs/API.md of the repository. It is not stend serve, the sidecar of a
// stand. Its flags:
//
//	--addr             STEND_SERVER_ADDR  127.0.0.1:7070  loopback only
//	--agent                                               execute the queue
//	--workers                             2               runs at once
//	--hold-on-failure                     30m             0 holds none
//	--retention                           720h            0 keeps the files
//	-d, --detach                                          in the background
//
// --workers and --hold-on-failure are those of the agent, see Agent and
// Hold; --retention is how long the files of a run stay, see History.
//
// It is the local mode of the server: one process, SQLite and no
// authentication. So it listens only on a loopback address, as 127.0.0.1,
// [::1] or localhost, and refuses any other, also a name that resolves to
// another address. It answers the host names localhost and every loopback
// address, and those of the UIs of the stands (see Proxy); any other gets
// 421, so a page of another site whose name was made to resolve to this
// machine cannot read it. A change asked by a page of another origin, a
// request other than GET, HEAD and OPTIONS, gets 403 on the pages and API
// of the server; on the UIs of the stands any request of such a page does,
// a read too (see Proxy). It logs JSON on stdout and stops on SIGINT or
// SIGTERM.
//
// stend server runs in the terminal. stend server -d starts it in the
// background, in a session of its own, and returns once it answers, with
// its address and its log, server.log in stend's home, which each start
// begins again. Either way the server records itself in server.json there
// once it answers, so these reach it from any directory:
//
//	stend server status   address, process, agent, uptime, log; exit 1: none
//	stend server stop     SIGTERM, then SIGKILL after 30s
//	stend server restart  the last server again, in the background, at its
//	                      address and with its flags
//
// A second stend server while one runs is refused; with -d it prints the
// address of the one that runs. A server runs while the process server.json
// names answers GET /health at its address, so one that was killed leaves
// server.json behind, and restart starts it again.
//
// The pages of the runs, of a run and of the environments follow the history
// live, also a stend suite in a terminal:
//
//   - Projects: the projects with their last run; a form adds the project of
//     a directory, as stend project add does.
//   - Runs: the runs, newest first, of a project or in a status.
//   - A run: its status, inputs, results as a tree of suites, files and
//     matrix variants, failed first, the log of a run of the agent as it
//     comes, links to its report, coverage report and log, and the buttons
//     Rerun and Cancel, which follow the rules of stend rerun and cancel.
//   - Environments: the stands of the history, whether they are up, their
//     hold and last run, buttons that hold a stand for 30 minutes or 2 hours
//     or release it, and the link to its UI (see Proxy).
//
// stend project add [dir] adds the project of a directory, or of one above
// it with .stend/stend.yaml, before it has runs; without a manifest the
// project is one of the history only, which the agent cannot run. stend
// project rm hides a project and keeps its runs; its next run brings it
// back. A project with a queued or running run is not removed.
//
// # Agent
//
// stend server --agent also executes the queue. stend rerun <id> and the
// Rerun button queue a run with the project, directory, stand and copy name
// of <id>; a run tested without a manifest has no stand and is refused. A
// rerun tests the files and sources of the directory as they are when it
// starts, not the revision of <id>: its revision is recorded when its suite
// starts.
// stend rerun prints the id of the new run, and notes when no agent answers
// at --addr (STEND_SERVER_ADDR, 127.0.0.1:7070) or when a person holds the
// stand: the run waits.
//
// Every second the agent takes the oldest queued run whose stand has no
// running run and is not held, while fewer than --workers run: the runs of
// one stand go one after another, those of different stands at the same
// time. It runs a run as children, in the directory and on the stand of the
// run:
//
//	stend -C <dir> up [--name N]
//	stend -C <dir> suite --run <id> --report [--name N]
//
// up runs only when the sidecar or the application of the stand does not run,
// with the defaults of stend up, not the flags a person gave it before. A
// failed up ends the run aborted, without the suite. The children get the
// environment stend server started with, without its ./.env, STEND_HISTORY
// and STEND_MANIFEST, with STEND_HOME of the server as an absolute path and
// STEND_AGENT_RUN=<id>: ${VAR} of the manifest come from there and from the
// env files of the project. Their output and the lines of the agent,
// [AGENT] ..., go to runs/<id>/log.txt. A run ends aborted with the reason
// when its directory has no manifest any more or names another stand, when
// the stand is of another checkout, when Docker does not answer, or when a
// child ends before the run does.
//
// stend cancel <id> and the Cancel button cancel a queued run at once. For a
// running run of the agent they ask the agent, which sends SIGTERM to the
// children, SIGKILL 10 seconds later, and the run ends canceled. A run of
// stend suite in a terminal is refused: Ctrl-C stops it there.
//
// When stend server --agent stops, the runs of its agent end interrupted
// and their children get SIGTERM, then SIGKILL after 5 seconds. The
// children run in a process group of their own. When the server is killed,
// on Linux its children die with it, and what they started is stopped once
// an agent runs again and finds the run stale. On other systems the
// children outlive it, and the agent stops their group then, if the group
// still runs the command of that run; on Windows it does not. On Windows
// the children are in no process group: a cancel or a stop kills the child
// at once, without SIGTERM, and what it started, docker exec and hurl,
// goes on.
//
// # Hold
//
// A held stand gets no run of the agent until the hold ends; stend suite in
// a terminal still runs on it.
//
//	stend env hold <stand> [--for 30m]   hold it for a person, from now
//	stend env hold <stand> --release     end its hold, whoever holds it
//
// <stand> is stend-<project>[_<name>] or <project>[/<name>] of a stand that a
// stend suite ran on. A person's hold replaces any other. When a run of the
// agent fails, the agent holds its stand for --hold-on-failure, 30 minutes
// by default, so that a person can look at it; such a hold names the run,
// and does not replace a person's hold. A rerun of a run of that stand ends
// it; a person's hold stays, and the rerun waits. A rerun queued while its
// run still runs keeps that run from holding the stand. stend down ends the
// hold of the stand it removes; stend prune lists the held stands apart and
// leaves them alone while they are held.
//
// # Proxy
//
// The UI of a stand opens through stend server at a host name of its own:
//
//	http://<project>.localhost:7070/          the default stand
//	http://<name>.<project>.localhost:7070/   the copy <name>
//
// and /envs/<stand>/ of the server redirects there. Browsers resolve every
// name below localhost to this machine by themselves; Safari may not, and
// then needs the name in /etc/hosts. The request goes to the port the
// sidecar publishes, its path, query and Host untouched, with
// X-Forwarded-For, -Host and -Proto, and the answer streams back, so the
// live pages of the sidecar work. The proxy looks the sidecar up again
// after 5 seconds. A stand that is not up, of another checkout, or whose
// sidecar does not answer gets a page that says so, with its hold and the
// command that starts it, and that loads again every 5 seconds. stend open
// still opens the UI at the port of the stand.
//
// A page of another origin cannot use the UI of a stand, whatever the
// method, since some reads of the sidecar act: GET /api/hurl/events runs
// the suites against the stand. Its request gets 403 and never reaches the
// sidecar when the browser says it comes from another site or from the
// pages of the server (Sec-Fetch-Site cross-site or same-site), unless it
// is a top-level navigation by GET (Sec-Fetch-Mode navigate,
// Sec-Fetch-Dest document), as a link opened in a tab or the redirect of
// /envs/<stand>/; and when its Origin has a host other than the request's.
// So a frame, an image, a fetch, an EventSource and a form posted in a tab
// are refused. The sidecar's own pages, an address typed in the browser, a
// link opened in a tab and a request without those headers, as curl, hurl
// and stend send, pass; a browser that sends neither header cannot be told
// apart and passes too.
//
// [Hurl]: https://hurl.dev
package main
