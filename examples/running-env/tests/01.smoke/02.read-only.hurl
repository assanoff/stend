# The API answers and checks its input. Nothing is stored: the order is refused.
GET http://{{host}}/orders
HTTP 200
[Asserts]
jsonpath "$" isCollection

GET http://{{host}}/orders/0
HTTP 404

POST http://{{host}}/orders
{"sku": "tea", "quantity": 0}
HTTP 400
