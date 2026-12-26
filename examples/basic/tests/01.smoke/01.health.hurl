# The application is up and reaches its database.
GET http://{{host}}/health
HTTP 200
[Asserts]
jsonpath "$.status" == "ok"
