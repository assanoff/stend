# Development

For contributors: how to build, test and release stend. The rules for code are in
[CLAUDE.md](../CLAUDE.md).

```sh
make dev              # templ generate, then stend serve from source
make build            # build/stend
make test
make test-docker      # integration tests with real Docker
make lint
make generate-templ   # regenerate *_templ.go after editing .templ files
```

The golden answers (`testdata/golden/`) are rewritten with `-update`, which only the packages
that have them take:

```sh
go test ./internal/core ./internal/cli ./internal/ui/shell \
  $(go list ./internal/plugins/... | grep -v /templates) -update
```

`docker-compose.yml` starts PostgreSQL, RabbitMQ and Centrifugo for a `stend serve` of its own;
copy each `*.env.example` to its `.env` name next to it.

Releases are tags, cut by [rel](https://github.com/assanoff/cmd/tree/master/rel): `rel next`, `rel auto`
(`.rel.yaml` holds what it verifies first).
