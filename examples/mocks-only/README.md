# mocks-only: an API to build a client against

A frontend or a mobile client works before its backend does: stend answers from
`mocks/mocks.yml`. No stand and no Docker; the ports 8080 (the mocks) and 8081 (the UI) must be
free.

```sh
stend serve --initial-mocks mocks/mocks.yml
```

It listens on 127.0.0.1. For a client on another machine or a phone add `--host 0.0.0.0`, which opens
both ports to the network: stend has no authentication, so do that only on a network you trust.

In another terminal:

```sh
curl 'http://localhost:8080/products?limit=2'
curl -H 'Content-Type: application/json' -d '{"product_id": 7}' http://localhost:8080/orders
curl -H 'Content-Type: application/json' -d '{"product_id": 13}' http://localhost:8080/orders
```

The same without stend on this machine, on other ports:

```sh
docker run --rm -p 127.0.0.1:18080:8080 -p 127.0.0.1:18081:8081 \
  -v "$PWD/mocks:/opt/stend/mocks" -e STEND_INITIAL_MOCKS=mocks/mocks.yml \
  ghcr.io/assanoff/stend
```

What to look at:

- `mocks/mocks.yml`: products made up by a template, a slow answer, a 409 for one product, and
  the headers a browser needs to call from another origin.
- `http://localhost:8081`: every request the client sent, and an editor of the mocks. It writes
  to `mocks/mocks.yml`, so a change can be committed.
- A request without a mock gets status 666 and says what came.
