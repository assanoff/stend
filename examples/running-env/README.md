# running-env: an environment stend did not start

There is no `.stend/` here. The environment is plain docker compose with stend as one more
container, and the tests run from this machine, which needs
[hurl](https://hurl.dev/docs/installation.html). The ports 18080, 18081 and 18090 must be free.

```sh
docker compose up -d --build --wait
stend suite --url http://localhost:18081   # every suite; resets through that stend
docker compose down -v
```

`tests/*/vars.env` holds the addresses. stend warns that its UI will not show the run: the
container has no copy of the tests.

## A smoke test after a deploy

The same files with other addresses, and only the suite that changes no data. A second copy of
the application, without stend, plays the environment:

```sh
APP_PORT=18090 docker compose -p example-staging up -d --build --wait app
stend suite --url http://localhost:18081 --only 01.smoke --vars staging.env
docker compose -p example-staging down -v
```

The exit code is 1 when a file fails, and `stend runs list` shows the run. The suite has no resets,
so nothing has to answer at `--url`; without a stend there is one more warning. Without `--only`
`stend suite` would run `02.orders` too, which empties a table: keep that to test environments.

## A Kubernetes namespace

stend manages no cluster; this is a sketch, to fit to yours. Run a pod of
`ghcr.io/assanoff/stend` beside the service, with `postgres.env` and the mocks in `/opt/stend`
as in `compose.yml`, and a Service for its port 8080, which the external URLs of the application
name. Then `kubectl port-forward` the application to 18080 and port 8081 of the pod to 18081, and
run the same `stend suite --url http://localhost:18081`. stend has no authentication and runs any
SQL: never expose it outside the namespace.
