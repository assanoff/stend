# An order is priced by the prices API and stored.
POST http://{{host}}/orders
{"sku": "tea", "quantity": 3}
HTTP 201
[Captures]
id: jsonpath "$.id"
[Asserts]
jsonpath "$.total" == 1350

GET http://{{host}}/orders/{{id}}
HTTP 200
[Asserts]
jsonpath "$.sku" == "tea"
jsonpath "$.quantity" == 3

# The same in the database, by SQL through stend.
QUERY http://{{stend_host}}/api/querier
```
SELECT sku, quantity, total FROM orders
```
HTTP 200
[Asserts]
jsonpath "$" count == 1
jsonpath "$[0].total" == 1350
