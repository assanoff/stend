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

A build of yours is not a release and has no image for the sidecar, so `stend up` stops with
`stend.image: required`. [The image of the sidecar](stands.md#the-image-of-the-sidecar) says how to
build one and name it in the manifest of the project you test.

The golden answers (`testdata/golden/`) are rewritten with `-update`, which only the packages
that have them take:

```sh
go test ./internal/core ./internal/cli ./internal/ui/shell \
  ./internal/scaffold ./internal/environ/compose \
  $(go list ./internal/plugins/... | grep -v /templates) -update
```

`docker-compose.yml` starts stend with the querier, publisher, consumer and websocket modules on,
and the PostgreSQL, RabbitMQ and Centrifugo they need. It publishes its ports on
127.0.0.1 only. For a `stend serve` from source start only these three,
`docker compose up -d postgres rabbitmq centrifugo`, and copy the `*.example` files of the modules
you want to the same names without `.example`.

Releases are tags, cut by [rel](https://github.com/assanoff/cmd/tree/master/rel): `rel next`, `rel auto`
(`.rel.yaml` holds what it verifies first). From the tag `.github/workflows/release.yml` publishes the
image and, by [goreleaser](https://goreleaser.com) (`.goreleaser.yaml`), the release page: archives,
checksums and the `feat:`, `fix:` and `perf:` commits. `goreleaser release --snapshot --clean` builds
the archives in `dist/` and publishes nothing.
