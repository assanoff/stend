# The list is newest first. The rows are seeded by SQL, so the test does not
# depend on how orders are created. The order of the file before is gone.
POST http://{{stend_host}}/api/querier
{
  "operation": "insert",
  "table": "orders",
  "rows": [
    {"sku": "tea", "quantity": 1, "total": 450},
    {"sku": "coffee", "quantity": 2, "total": 1800}
  ]
}
HTTP 200

GET http://{{host}}/orders
HTTP 200
[Asserts]
jsonpath "$" count == 2
jsonpath "$[0].sku" == "coffee"
jsonpath "$[1].sku" == "tea"
