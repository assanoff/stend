# The application of the examples

A small service in Go: it takes orders, asks an external API for the price of each one, and
keeps them in PostgreSQL. It is a module of its own; stend does not depend on it.

| Request | Answer |
|---|---|
| `POST /orders` `{"sku": "tea", "quantity": 2}` | 201 and the order; 400 invalid, 422 unknown sku, 502 or 504 when the prices API is away or slow |
| `GET /orders`, `GET /orders/{id}` | the newest 100 orders, one order or 404 |
| `GET /health` | 200, or 503 without the database |

It needs `DATABASE_URL` and `PRICES_URL`, whose `GET /prices/{sku}` answers `{"price": 450}`,
in cents. `compose.yml` starts it with its database; the examples build their stands on that file.
