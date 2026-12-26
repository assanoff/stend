# One client: creates an order and reads it back. It touches only its own
# order, so many copies of this file can run at the same time.
POST http://{{host}}/orders
{"sku": "tea", "quantity": 2}
HTTP 201
[Captures]
id: jsonpath "$.id"
[Asserts]
jsonpath "$.total" == 900
duration < 500

GET http://{{host}}/orders/{{id}}
HTTP 200
[Asserts]
jsonpath "$.quantity" == 2
duration < 500
