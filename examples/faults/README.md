# faults: what the service answers when something breaks

[toxiproxy](https://github.com/Shopify/toxiproxy) stands between the application and what it
depends on. The tests cut and slow the connections through its API.

```sh
stend test       # start the stand, run every suite
stend logs app   # what the application logged about it
stend down -v    # remove the stand
```

What to look at:

- `.stend/compose.yml` adds toxiproxy to the stand and points the application at it;
  `.stend/toxiproxy.json` names the two connections, `prices` and `postgres`.
- `tests/01.prices/`: an API that is cut gives a 502 at once, one that is 300 ms slower still
  gives an order, one that is 3 s slower gives a 504 after a second. No order is stored.
- `tests/02.database/`: without the database the health check and the requests give a 503; when
  it is back the application recovers without a restart.
- Every file starts with `POST /reset` of toxiproxy, so a test that failed halfway does not
  break the next one. The SQL of stend goes to the database directly and works in an outage.
