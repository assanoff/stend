# What the application sent to the prices API: one request, for the right
# product. The history of the mock server starts clean, with mocks/mocks.yml.
POST http://{{stend_host}}/api/mockserver/api/reset
HTTP 200

POST http://{{stend_host}}/api/mockserver/mocks/reload
HTTP 200

POST http://{{host}}/orders
{"sku": "tea", "quantity": 1}
HTTP 201

GET http://{{stend_host}}/api/mockserver/api/history
HTTP 200
[Asserts]
jsonpath "$" count == 1
jsonpath "$[0].request.method" == "GET"
jsonpath "$[0].request.path" == "/prices/tea"
