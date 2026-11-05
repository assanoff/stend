package querier

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeRequest(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		wantOp  string
		wantSQL string
		wantErr bool
	}{
		{
			name:    "plain-text raw SQL",
			body:    "SELECT id FROM orders WHERE status = 'active' LIMIT 10",
			wantOp:  opRaw,
			wantSQL: "SELECT id FROM orders WHERE status = 'active' LIMIT 10",
		},
		{
			name:    "plain-text with leading whitespace/newline",
			body:    "\n  SELECT 1\n",
			wantOp:  opRaw,
			wantSQL: "\n  SELECT 1\n",
		},
		{
			name:   "json model select",
			body:   `{"operation":"select","table":"orders"}`,
			wantOp: opSelect,
		},
		{
			name:    "json model raw",
			body:    `{"operation":"raw","sql":"SELECT 1"}`,
			wantOp:  opRaw,
			wantSQL: "SELECT 1",
		},
		{name: "empty body", body: "   ", wantErr: true},
		{name: "json without operation", body: `{"table":"orders"}`, wantErr: true},
		{name: "malformed json", body: `{"operation":`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("QUERY", "/api/querier", strings.NewReader(tt.body))
			req, err := decodeRequest(r)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", req)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if req.Operation != tt.wantOp {
				t.Errorf("operation: got %q want %q", req.Operation, tt.wantOp)
			}
			if tt.wantSQL != "" && req.SQL != tt.wantSQL {
				t.Errorf("sql: got %q want %q", req.SQL, tt.wantSQL)
			}
		})
	}
}
