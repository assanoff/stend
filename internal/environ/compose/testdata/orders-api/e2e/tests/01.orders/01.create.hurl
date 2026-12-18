# A new order is stored and charged at payments.

# Mocks and history of the mock engine as at the start: reset drops both,
# reload brings back the mocks of mocks/mocks.yml.
POST http://{{stend_host}}/api/mockserver/api/reset
HTTP 200

POST http://{{stend_host}}/api/mockserver/mocks/reload
HTTP 200

POST http://{{host}}/orders
{"customer": "{{newUuid}}", "amount": 1200}
HTTP 201
[Captures]
id: jsonpath "$.id"
customer: jsonpath "$.customer"
[Asserts]
jsonpath "$.id" == 1
jsonpath "$.status" == "paid"
jsonpath "$.payment_id" == "pay-1"

GET http://{{host}}/orders/{{id}}
HTTP 200
[Asserts]
jsonpath "$.customer" == "{{customer}}"
jsonpath "$.amount" == 1200
jsonpath "$.status" == "paid"

# payments was asked once, for this order.
GET http://{{stend_host}}/api/mockserver/api/history
[Query]
path: ^/v1/payments$
HTTP 200
[Asserts]
jsonpath "$" count == 1
jsonpath "$[0].request.body.order_id" == {{id}}
jsonpath "$[0].request.body.customer" == "{{customer}}"
jsonpath "$[0].request.body.amount" == 1200
