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
