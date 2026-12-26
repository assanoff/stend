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
