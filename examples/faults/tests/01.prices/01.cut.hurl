# The prices API is away: the client gets a 502 at once and no order is stored.

# Every file starts with whole connections, whatever the one before left.
POST http://{{toxiproxy_host}}/reset
HTTP 204

POST http://{{toxiproxy_host}}/proxies/prices
{"enabled": false}
HTTP 200

POST http://{{host}}/orders
{"sku": "tea", "quantity": 1}
HTTP 502
[Asserts]
jsonpath "$.error" == "the prices API is unavailable"
duration < 500

QUERY http://{{stend_host}}/api/querier
```
SELECT id FROM orders
```
HTTP 200
[Asserts]
jsonpath "$" count == 0

# It comes back, and so do the orders.
POST http://{{toxiproxy_host}}/proxies/prices
{"enabled": true}
HTTP 200

POST http://{{host}}/orders
{"sku": "tea", "quantity": 1}
HTTP 201
