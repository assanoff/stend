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
//  1. stend up --source DIR;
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
// stend down -v removes the volumes and the state of a stand. The latest report
// of the default stand stays. stend prune removes the stands of this machine
// whose project directory is gone, after a yes. It touches only compose
// projects all of whose containers carry stend.io/managed. Neither removes the
// images compose built for a stand; they are listed by
//
//	docker image ls --filter label=com.docker.compose.project=stend-<project>
//
// and those of a copy N by stend-<project>_<N>.
//
// # Copies
//
// stend up --name N starts a copy of the stand, which runs beside the others:
// compose project stend-<project>_<N>, state and report in
// .stend/state/envs/<N>/. down, logs, exec, open, suite, run, report and
// coverage take --name too.
//
// Bring copies of one checkout up one after the other: the build.run of each
// writes into the same sources. Their suites can then run at the same time,
// each with its own database and mock history. A network with a fixed ipam
// subnet cannot have two copies: Docker refuses the overlapping pool. A
// directory of this machine that a service other than the application mounts
// writable is shared by every copy, as two databases on one data directory:
// stend up --name warns about it; give the service a named volume.
//
// Two checkouts of one project share the default stand name. up, down, logs,
// exec and open refuse a stand started from another directory and suggest
// --name.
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
// stand of this machine. down, logs, exec and open take --name N for a copy.
//
//	init [--dir D] [--source DIR|URL] [--app SERVICE] [--workspace]
//	                               write .stend/ of a project, see Init
//	check                          every problem of the manifest, Docker and
//	                               compose, the sources and the services
//	config                         the values of the manifest with their files
//	up [--name N] [--source DIR] [--fixed-ports] [--no-cover]
//	                               build and start the stand, print its addresses
//	down [-v]                      stop and remove it; -v also its volumes and state
//	ps                             the stands with their addresses; in a workspace
//	                               root, those of all its projects
//	logs [-f] [-n N] [SERVICE]     the log of the stand or of one service
//	exec SERVICE -- CMD [ARG...]   run a command in a service, exit with its code
//	open [app|report|coverage]     open the UI, the application or a report
//	prune [-y]                     remove the stands whose project directory is gone
//
// The commands of runs and reports work with a stand or without one:
//
//	run <suite|dir|file.hurl>      run on the current state, without resets
//	suite                          run every suite of the project with resets,
//	                               matrix and app env
//	report open                    open the latest HTML report
//	coverage report [--src DIR]    build a coverage report
//	coverage open                  open the coverage report
//
// In a project they take --name N, run hurl in the sidecar of the stand and
// use the report of the stand. stend run looks a suite or a file up in the
// working directory, then in dir and in tests/ of dir. STEND_MANIFEST=0 makes
// them ignore the manifest, to compare both ways during a migration.
//
// The client commands talk to a running stend at --url, STEND_URL or
// http://localhost:8081, also in a project: they do not look up its stands, so
// give them the UI address stend ps prints. So does stend suite without a
// manifest, for its truncate resets and its live progress; with one it talks
// to the sidecar and ignores --url. stend scenario run runs hurl on this
// machine.
//
//	serve                          start the server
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
// report/ there itself.
//
// # Coverage
//
// stend shows which code of the service the tests ran. In a project it is the
// key coverage. build.run builds the application with ${STEND_COVER_FLAGS}, and
// the application writes its counters to coverage.dir (default /covdata), a
// directory of the state of the stand. After the run stend suite stops and
// starts the application, so Go writes the counters, and builds the report into
// coverage/ of the report. When stend up builds another binary, it drops the
// counters of the one before. stend up --no-cover starts a stand without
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
// coverage-go.html of Go.
//
// [Hurl]: https://hurl.dev
package main
