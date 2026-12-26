# A slow prices API. The application waits one second for it, no longer.
POST http://{{toxiproxy_host}}/reset
HTTP 204

# 300 ms more: slower, and still an order.
POST http://{{toxiproxy_host}}/proxies/prices/toxics
{"name": "slow", "type": "latency", "attributes": {"latency": 300}}
HTTP 200

POST http://{{host}}/orders
{"sku": "tea", "quantity": 1}
HTTP 201
[Asserts]
duration >= 300
duration < 1000

# 3 seconds more: the application gives up after its one second.
POST http://{{toxiproxy_host}}/proxies/prices/toxics/slow
{"attributes": {"latency": 3000}}
HTTP 200

POST http://{{host}}/orders
{"sku": "tea", "quantity": 1}
HTTP 504
[Asserts]
jsonpath "$.error" == "the prices API is too slow"
duration >= 1000
duration < 2000

POST http://{{toxiproxy_host}}/reset
HTTP 204
