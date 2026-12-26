# The application runs with FEATURE of this pass. A key of env is the
# environment of the application, not a variable of hurl: the test sees
# only that the application got one of the values.
GET http://{{host}}/feature
HTTP 200
[Asserts]
jsonpath "$.feature" matches "^(on|off)$"

# The orders are gone before each pass.
GET http://{{host}}/orders
HTTP 200
[Asserts]
jsonpath "$" count == 0

# The gRPC API of the application, which was started again just now, through
# the bridge of the sidecar. The body is the request message as JSON; none is
# the empty message.
POST http://{{stend_host}}/api/grpc/grpc.health.v1.Health/Check
HTTP 200
[Asserts]
jsonpath "$.code" == "OK"
jsonpath "$.body.status" == "SERVING"

# A refused call is HTTP 200 as well: code says how the call ended.
POST http://{{stend_host}}/api/grpc/grpc.health.v1.Health/Check
{"service": "payments"}
HTTP 200
[Asserts]
jsonpath "$.code" == "NOT_FOUND"
jsonpath "$.body" == null

# The application asks the gRPC API of payments, which the mock engine answers.
# Mocks and history as at the start: another pass was here.
POST http://{{stend_host}}/api/mockserver/api/reset
HTTP 200

POST http://{{stend_host}}/api/mockserver/mocks/reload
HTTP 200

GET http://{{host}}/payments/pay-1
HTTP 200
[Asserts]
jsonpath "$.status" == "settled"
jsonpath "$.amount" == 1200

GET http://{{host}}/payments/pay-2
HTTP 502
[Asserts]
jsonpath "$.code" == "NotFound"
jsonpath "$.error" == "no such payment"

# payments is down for one call. Mocks are sent as a list.
POST http://{{stend_host}}/api/mockserver/api/mocks
Content-Type: application/json
[{
  "request": {"path": "/payments.v1.Payments/Status"},
  "response": {"headers": {"grpc-status": "UNAVAILABLE"}},
  "context": {"times": 1}
}]
HTTP 200

GET http://{{host}}/payments/pay-1
HTTP 502
[Asserts]
jsonpath "$.code" == "Unavailable"

# What the application asked for: the message is JSON, here a string.
GET http://{{stend_host}}/api/mockserver/api/history
[Query]
path: ^/payments.v1.Payments/Status$
HTTP 200
[Asserts]
jsonpath "$" count == 3
jsonpath "$[0].request.body" == "\"pay-1\""
jsonpath "$[1].response.headers['Grpc-Status'][0]" == "NOT_FOUND"
jsonpath "$[2].response.headers['Grpc-Status'][0]" == "UNAVAILABLE"
