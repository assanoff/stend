# A refused order gets a reason and leaves nothing in the table.
POST http://{{host}}/orders
{"quantity": 1}
HTTP 400
[Asserts]
jsonpath "$.error" == "sku is required"

POST http://{{host}}/orders
{"sku": "tea", "quantity": 0}
HTTP 400
[Asserts]
jsonpath "$.error" == "quantity must be 1 to 1000"

GET http://{{host}}/orders/1
HTTP 404

QUERY http://{{stend_host}}/api/querier
```
SELECT id FROM orders
```
HTTP 200
[Asserts]
jsonpath "$" count == 0
