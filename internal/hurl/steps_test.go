package hurl

import "testing"

func TestParseSteps_HeaderAndTitles(t *testing.T) {
	src := `# orders-api order API tests
# Run with: hurl --test ...

# =============================================================================
# Test 0: Truncate all orders
# =============================================================================
POST http://{{stend_host}}/api/querier
Content-Type: application/json
{
  "operation": "truncate",
  "tables": ["orders", "order_items"]
}

HTTP 200
[Asserts]
jsonpath "$.status" == "ok"

    # =============================================================================
    # Test 1: Create order
    # =============================================================================
    POST http://{{host}}/orders-api/api/v1/orders
    Content-Type: application/json

    {
        "customer": "Alice"
    }

    HTTP 200
    [Asserts]
    jsonpath "$.error_code" == 0
    jsonpath "$.data.id" isInteger
`
	pf := ParseSteps(src)
	if pf.Header != "orders-api order API tests\nRun with: hurl --test ..." { //nolint
		t.Fatalf("header:\n%q", pf.Header)
	}
	if len(pf.Steps) != 2 {
		t.Fatalf("steps=%d, want 2", len(pf.Steps))
	}
	s0 := pf.Steps[0]
	if s0.Title != "Test 0: Truncate all orders" {
		t.Errorf("s0.Title=%q", s0.Title)
	}
	if s0.Method != "POST" || s0.Status != 200 || s0.Asserts != 1 {
		t.Errorf("s0 method/status/asserts = %q/%d/%d", s0.Method, s0.Status, s0.Asserts)
	}
	// step0 must not capture the file header
	if s0.StartLine != 4 {
		t.Errorf("s0.StartLine=%d, want 4 (# ==== of Test 0)", s0.StartLine)
	}
	s1 := pf.Steps[1]
	if s1.Title != "Test 1: Create order" {
		t.Errorf("s1.Title=%q", s1.Title)
	}
	// an indented method must be recognized
	if s1.Method != "POST" || s1.Asserts != 2 {
		t.Errorf("s1 method/asserts = %q/%d", s1.Method, s1.Asserts)
	}
}

func TestParseSteps_TitleAndDescriptionSplit(t *testing.T) {
	src := `# =============================================================================
# Order review IDOR regression — SEC-101
#
# POST /review checks the order owner.
# Fail-closed: another user's order -> 403.
# =============================================================================
POST http://{{host}}/orders-api/api/v1/orders/review
HTTP 403
`
	pf := ParseSteps(src)
	if len(pf.Steps) != 1 {
		t.Fatalf("steps=%d, want 1", len(pf.Steps))
	}
	s := pf.Steps[0]
	if s.Title != "Order review IDOR regression — SEC-101" {
		t.Errorf("title=%q", s.Title)
	}
	want := "POST /review checks the order owner.\nFail-closed: another user's order -> 403."
	if s.Description != want {
		t.Errorf("desc=%q, want %q", s.Description, want)
	}
	if s.Status != 403 {
		t.Errorf("status=%d", s.Status)
	}
}

func TestParseSteps_BraceInJSONNotABoundary(t *testing.T) {
	// a method-like line inside a JSON string must not split the step
	src := `# Test: raw sql
POST http://{{stend_host}}/api/querier
{
  "operation": "raw",
  "query": "DELETE FROM t WHERE method = 'POST /x'"
}
HTTP 200
`
	pf := ParseSteps(src)
	if len(pf.Steps) != 1 {
		t.Fatalf("steps=%d, want 1 (body must not split)", len(pf.Steps))
	}
}

func TestParseSteps_UnbalancedBraceStillSplits(t *testing.T) {
	// a broken body (an extra opening brace) must NOT collapse the file into one step
	src := `# Test A
POST http://{{host}}/a
{ {
  "x": 1
}
HTTP 200

# Test B
GET http://{{host}}/b
HTTP 200
`
	pf := ParseSteps(src)
	if len(pf.Steps) != 2 {
		t.Fatalf("steps=%d, want 2 even with unbalanced braces in body", len(pf.Steps))
	}
	if pf.Steps[0].Title != "Test A" || pf.Steps[1].Title != "Test B" {
		t.Errorf("titles=%q,%q", pf.Steps[0].Title, pf.Steps[1].Title)
	}
}

func TestParseSteps_BareMethodNoComment(t *testing.T) {
	src := `GET http://{{host}}/ping
HTTP 200
`
	pf := ParseSteps(src)
	if len(pf.Steps) != 1 {
		t.Fatalf("steps=%d, want 1", len(pf.Steps))
	}
	if pf.Steps[0].Title != "GET http://{{host}}/ping" {
		t.Errorf("fallback title=%q", pf.Steps[0].Title)
	}
}

func TestParseSteps_QueryMethod(t *testing.T) {
	// QUERY (RFC 10008) starts a step like any other method; the step above
	// must not swallow it.
	src := `# Seed
POST http://{{host}}/api/querier
{"operation": "insert"}
HTTP 200

# Check
QUERY http://{{host}}/api/querier
{"operation": "select"}
HTTP 200
`
	pf := ParseSteps(src)
	if len(pf.Steps) != 2 {
		t.Fatalf("steps=%d, want 2", len(pf.Steps))
	}
	if s := pf.Steps[1]; s.Title != "Check" || s.Method != "QUERY" {
		t.Errorf("step 1: title=%q method=%q", s.Title, s.Method)
	}
}

func TestParseSteps_MalformedStillSplits(t *testing.T) {
	// an unterminated string (which hurlfmt chokes on) must not break the step parser
	src := `# Test A
GET http://{{host}}/a
HTTP 200
[Asserts]
jsonpath "$.data.end_date" == "2024-05-15

# Test B
GET http://{{host}}/b
HTTP 200
`
	pf := ParseSteps(src)
	if len(pf.Steps) != 2 {
		t.Fatalf("steps=%d, want 2 even with unterminated literal", len(pf.Steps))
	}
	if pf.Steps[0].Title != "Test A" || pf.Steps[1].Title != "Test B" {
		t.Errorf("titles=%q,%q", pf.Steps[0].Title, pf.Steps[1].Title)
	}
}

func TestParseSteps_LineRangesSpliceable(t *testing.T) {
	src := `# Test 0
GET http://{{host}}/a
HTTP 200

# Test 1
GET http://{{host}}/b
HTTP 200
`
	pf := ParseSteps(src)
	if len(pf.Steps) != 2 {
		t.Fatalf("steps=%d", len(pf.Steps))
	}
	// ranges don't overlap and cover the file contiguously
	if pf.Steps[0].StartLine != 1 {
		t.Errorf("s0.StartLine=%d", pf.Steps[0].StartLine)
	}
	if pf.Steps[1].StartLine != pf.Steps[0].EndLine+1 {
		t.Errorf("ranges not contiguous: s0.End=%d s1.Start=%d", pf.Steps[0].EndLine, pf.Steps[1].StartLine)
	}
}

func TestParseSteps_Empty(t *testing.T) {
	pf := ParseSteps("")
	if len(pf.Steps) != 0 || pf.Header != "" {
		t.Errorf("empty parse: steps=%d header=%q", len(pf.Steps), pf.Header)
	}
}
