# The list is newest first. The orders come from the seed, so the test does
# not depend on how orders are created.
GET http://{{host}}/orders
HTTP 200
[Asserts]
jsonpath "$" count == 3
jsonpath "$[0].id" == 3
jsonpath "$[0].total" == 1350
jsonpath "$[2].id" == 1
