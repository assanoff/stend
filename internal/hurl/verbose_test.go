package hurl

import (
	"strings"
	"testing"
)

const sampleVerbose = `$ hurl --no-assert --very-verbose (step 0: Test 0: Truncate all orders)
* Parallel run using 1 workers
* ------------------------------------------------------------------------------
* Executing entry 1
* Request:
* POST http://localhost:3030/api/querier
* Request can be run with the following curl command:
* curl --header 'X-User: 101' --header 'Content-Type: application/json' --data $'{...}' 'http://localhost:3030/api/querier'
**   Trying 127.0.0.1:3030...
** Connected to localhost (127.0.0.1) port 3030 (#0)
> POST /api/querier HTTP/1.1
> Host: localhost:3030
> X-User: 101
> Content-Type: application/json
>
* Request body:
* {
*   "operation": "truncate",
*   "restart_identity": true,
*   "tables": ["orders", "order_items"]
* }
** Connection #0 to host localhost left intact
* Response: (received 91 bytes in 52 ms)
*
< HTTP/1.1 200 OK
< Content-Type: application/json
< Content-Length: 91
<
* Response body:
* {"restart_identity":true,"status":"ok","truncated":["orders","order_items"]}
*
* Timings:
* total: 52417 µs
Success /tmp/step-4193781553.hurl (1 request(s) in 52 ms)`

func TestParseVerbose(t *testing.T) {
	v := ParseVerbose(sampleVerbose)

	if v.Meta != "91 bytes in 52 ms" {
		t.Errorf("Meta = %q, want %q", v.Meta, "91 bytes in 52 ms")
	}
	if !v.HasResp || !v.HasReq {
		t.Fatalf("HasResp=%v HasReq=%v, want both true", v.HasResp, v.HasReq)
	}
	if len(v.RespHead) == 0 || v.RespHead[0] != "HTTP/1.1 200 OK" {
		t.Errorf("RespHead[0] = %v, want status line", v.RespHead)
	}
	if !strings.Contains(strings.Join(v.ReqHead, "\n"), "POST /api/querier HTTP/1.1") {
		t.Errorf("ReqHead missing request line: %v", v.ReqHead)
	}
	if !strings.HasPrefix(v.ReqCurl, "curl ") {
		t.Errorf("ReqCurl = %q", v.ReqCurl)
	}
	// the response body is pretty JSON (multi-line, indented).
	if !strings.Contains(v.RespBody, "\"status\": \"ok\"") || !strings.Contains(v.RespBody, "\n") {
		t.Errorf("RespBody not pretty JSON:\n%s", v.RespBody)
	}
	// the request body is valid JSON → pretty.
	if !strings.Contains(v.ReqBody, "\"operation\": \"truncate\"") {
		t.Errorf("ReqBody not parsed:\n%s", v.ReqBody)
	}
}

const sampleTwoEntries = `* Parallel run using 1 workers
* Executing 2/3 entries
* ------------------------------------------------------------------------------
* Executing entry 1
> GET /login HTTP/1.1
< HTTP/1.1 302 Found
* Captures:
* login_state: abc
* ------------------------------------------------------------------------------
* Executing entry 2
> GET /callback?state=abc HTTP/1.1
< HTTP/1.1 200 OK
error: Assert status code`

func TestLastEntry(t *testing.T) {
	n, section := LastEntry(sampleTwoEntries)
	if n != 2 {
		t.Fatalf("entry = %d, want 2", n)
	}
	v := ParseVerbose(section)
	if len(v.ReqHead) != 1 || v.ReqHead[0] != "GET /callback?state=abc HTTP/1.1" {
		t.Errorf("ReqHead = %v, want only the last entry's request", v.ReqHead)
	}
	if !strings.HasSuffix(section, "error: Assert status code") {
		t.Errorf("section lost trailing hurl error:\n%s", section)
	}
}

func TestLastEntry_NoMarkers(t *testing.T) {
	raw := "error: Undefined variable"
	if n, section := LastEntry(raw); n != 0 || section != raw {
		t.Fatalf("got (%d, %q), want (0, raw)", n, section)
	}
}
