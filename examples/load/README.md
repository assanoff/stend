# load: a light load check

hurl repeats a file and runs it in parallel, so a test you have is also a small load. The
last command needs [jq](https://jqlang.org).

```sh
stend up
stend exec stend -- hurl --test --jobs 8 --repeat 500 --variable host=app:8080 \
  tests/01.orders/01.create.hurl
stend exec stend -- sh -c 'rm -rf /tmp/load; hurl --test --jobs 8 --repeat 500 \
  --variable host=app:8080 --report-json /tmp/load tests/01.orders/01.create.hurl >&2
  cat /tmp/load/report.json' | jq -rf latency.jq
stend down -v
```

What to look at:

- The summary of hurl: files, requests per second, failures. The command fails when one of the
  500 runs does, also when an answer took longer than `duration < 500` of the file.
- hurl prints no latencies; `latency.jq` counts p50, p95 and p99 of each request from its JSON
  report.
- `stend exec stend` runs hurl in the container of stend, beside the application. It is not a
  run of `stend suite`: no resets, no history, and the variables are given by hand.
- The file touches only the order it created. One that counts rows or resets mocks cannot run
  beside itself.

This finds a slow query or a lock. For real load add k6 or vegeta to the compose files of the
stand.
