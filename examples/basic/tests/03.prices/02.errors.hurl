# A product the prices API does not know, then an API that fails once.
POST http://{{host}}/orders
{"sku": "unicorn", "quantity": 1}
HTTP 422
[Asserts]
jsonpath "$.error" == "unknown sku"

# A mock for this test only; it answers one request.
POST http://{{stend_host}}/api/mockserver/api/mocks
Content-Type: application/json
{
  "request": {"method": "GET", "path": "/prices/tea"},
  "response": {"status": 500},
  "context": {"times": 1}
}
HTTP 200

POST http://{{host}}/orders
{"sku": "tea", "quantity": 1}
HTTP 502
[Asserts]
jsonpath "$.error" == "the prices API is unavailable"

POST http://{{host}}/orders
{"sku": "tea", "quantity": 1}
HTTP 201

QUERY http://{{stend_host}}/api/querier
```
SELECT id FROM orders
```
HTTP 200
[Asserts]
jsonpath "$" count == 1
