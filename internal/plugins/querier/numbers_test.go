package querier

import (
	"reflect"
	"testing"
)

// A number of a request reaches the database with all its digits.
func TestNumberArgs(t *testing.T) {
	const body = `{"operation": "raw", "sql": "SELECT 1",
		"rows": [{"id": 9007199254740993, "meta": {"ref": 1234567890123456789}}],
		"set": {"price": 1.5, "total": 123456789012345678901234567890},
		"where": [{"column": "id", "op": "in", "value": [9007199254740995, -1]}],
		"args": [9007199254740997, 2e3, "x", null]}`
	var req QuerierRequest
	if err := decodeJSON([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	req.Table = "t"

	_, insert, err := buildInsert(&req)
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	_, update, err := buildUpdate(&req)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	tests := []struct {
		name string
		got  []any
		want []any
	}{
		{"insert", insert, []any{int64(9007199254740993), `{"ref":1234567890123456789}`}},
		{"update", update, []any{1.5, "123456789012345678901234567890",
			int64(9007199254740995), int64(-1)}},
		{"raw", req.rawArgs(), []any{int64(9007199254740997), 2000.0, "x", nil}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !reflect.DeepEqual(tt.got, tt.want) {
				t.Errorf("args = %#v, want %#v", tt.got, tt.want)
			}
		})
	}
}
