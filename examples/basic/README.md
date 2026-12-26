# basic: a stand and its suites

`stend test` builds the application of [../app](../app/), starts it with PostgreSQL and stend,
and runs the hurl files of `tests/` inside that stand.

```sh
stend test                            # start the stand, run every suite
stend suite --only 02.orders          # one suite, or a file of it, with its resets
stend run 03.prices/01.request.hurl   # one file, on the data that is there: no resets
stend db query "SELECT * FROM orders"
stend seed orders                     # load seeds/orders.sql by hand
stend open                            # the UI: mocks and their history, SQL, the tests
stend down -v                         # remove the stand
```

The first run builds images; the next ones take seconds, as the stand stays up.

What to look at:

- `.stend/stend.yaml`: the stand. It adds stend to the compose file of the application, which
  stays as it is.
- `tests/02.orders/suite.conf`: the table is emptied before the suite and between its files, so
  no test depends on another.
- `tests/02.orders/01.create.hurl`: a request to the API, then a check of the row by SQL.
- `seeds/orders.sql`: orders that exist before a test. `tests/04.list/suite.conf` names it, and
  `reset.seed` of the manifest loads it.
- `mocks/mocks.yml`: the external API. `tests/03.prices/` checks what the application asked it,
  and makes it fail once with a mock of its own.
