# The database is away: the health check and the requests say so with a 503,
# and the application recovers by itself, without a restart.
POST http://{{toxiproxy_host}}/reset
HTTP 204

POST http://{{host}}/orders
{"sku": "tea", "quantity": 2}
HTTP 201
[Captures]
id: jsonpath "$.id"

POST http://{{toxiproxy_host}}/proxies/postgres
{"enabled": false}
HTTP 200

GET http://{{host}}/health
HTTP 503

GET http://{{host}}/orders/{{id}}
HTTP 503
[Asserts]
jsonpath "$.error" == "the database is unavailable"

POST http://{{host}}/orders
{"sku": "tea", "quantity": 1}
HTTP 503

POST http://{{toxiproxy_host}}/proxies/postgres
{"enabled": true}
HTTP 200

# The health check is asked again until it passes, not after a fixed pause.
GET http://{{host}}/health
[Options]
retry: 20
retry-interval: 200ms
HTTP 200

GET http://{{host}}/orders/{{id}}
HTTP 200
[Asserts]
jsonpath "$.quantity" == 2

# Only the order that was answered with 201 is stored.
QUERY http://{{stend_host}}/api/querier
```
SELECT id FROM orders
```
HTTP 200
[Asserts]
jsonpath "$" count == 1
