package querier

import (
	"encoding/base64"
	"reflect"
	"testing"
)

func TestBuildSelect(t *testing.T) {
	tests := []struct {
		name     string
		req      QuerierRequest
		wantSQL  string
		wantArgs []any
		wantErr  bool
	}{
		{
			name:     "all columns default limit",
			req:      QuerierRequest{Table: "orders"},
			wantSQL:  `SELECT * FROM "orders" LIMIT 100`,
			wantArgs: nil,
		},
		{
			name:     "columns + eq where",
			req:      QuerierRequest{Table: "orders", Columns: []string{"id", "status"}, Where: []Predicate{{Column: "status", Op: "eq", Value: "active"}}},
			wantSQL:  `SELECT "id", "status" FROM "orders" WHERE "status" = $1 LIMIT 100`,
			wantArgs: []any{"active"},
		},
		{
			name: "mixed ops AND with order_by + limit/offset",
			req: QuerierRequest{
				Table:   "orders",
				Where:   []Predicate{{Column: "status", Op: "eq", Value: "active"}, {Column: "amount", Op: "gte", Value: float64(100)}, {Column: "deleted_at", Op: "isnull"}},
				OrderBy: []OrderField{{Column: "created_at", Dir: "desc", Nulls: "last"}, {Column: "id"}},
				Limit:   new(50), Offset: new(100),
			},
			wantSQL:  `SELECT * FROM "orders" WHERE "status" = $1 AND "amount" >= $2 AND "deleted_at" IS NULL ORDER BY "created_at" DESC NULLS LAST, "id" ASC LIMIT 50 OFFSET 100`,
			wantArgs: []any{"active", float64(100)},
		},
		{
			name:     "in expands to per-element placeholders",
			req:      QuerierRequest{Table: "t", Where: []Predicate{{Column: "id", Op: "in", Value: []any{float64(1), float64(2), float64(3)}}}},
			wantSQL:  `SELECT * FROM "t" WHERE "id" IN ($1, $2, $3) LIMIT 100`,
			wantArgs: []any{float64(1), float64(2), float64(3)},
		},
		{
			name:     "between takes a pair",
			req:      QuerierRequest{Table: "t", Where: []Predicate{{Column: "created_at", Op: "between", Value: []any{"2026-01-01", "2026-02-01"}}}},
			wantSQL:  `SELECT * FROM "t" WHERE "created_at" BETWEEN $1 AND $2 LIMIT 100`,
			wantArgs: []any{"2026-01-01", "2026-02-01"},
		},
		{
			name:     "match any → OR",
			req:      QuerierRequest{Table: "t", Match: "any", Where: []Predicate{{Column: "a", Op: "eq", Value: "1"}, {Column: "b", Op: "eq", Value: "2"}}},
			wantSQL:  `SELECT * FROM "t" WHERE "a" = $1 OR "b" = $2 LIMIT 100`,
			wantArgs: []any{"1", "2"},
		},
		{name: "invalid table", req: QuerierRequest{Table: "bad;drop"}, wantErr: true},
		{name: "invalid column", req: QuerierRequest{Table: "t", Columns: []string{"a", "b;c"}}, wantErr: true},
		{name: "invalid where op", req: QuerierRequest{Table: "t", Where: []Predicate{{Column: "a", Op: "bogus", Value: 1}}}, wantErr: true},
		{name: "comparison without a value", req: QuerierRequest{Table: "t", Where: []Predicate{{Column: "a", Op: "neq"}}}, wantErr: true},
		{name: "null in a list", req: QuerierRequest{Table: "t", Where: []Predicate{{Column: "a", Op: "notin", Value: []any{"1", nil}}}}, wantErr: true},
		{name: "in without array", req: QuerierRequest{Table: "t", Where: []Predicate{{Column: "a", Op: "in", Value: "1"}}}, wantErr: true},
		{name: "limit over hard cap", req: QuerierRequest{Table: "t", Limit: new(9999)}, wantErr: true},
		{name: "negative offset", req: QuerierRequest{Table: "t", Offset: new(-1)}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotSQL, gotArgs, err := buildSelect(&tt.req)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got SQL=%q", gotSQL)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotSQL != tt.wantSQL {
				t.Errorf("SQL mismatch:\n got: %s\nwant: %s", gotSQL, tt.wantSQL)
			}
			if !reflect.DeepEqual(gotArgs, tt.wantArgs) {
				t.Errorf("args mismatch: got %#v want %#v", gotArgs, tt.wantArgs)
			}
		})
	}
}

func TestBuildInsert(t *testing.T) {
	// columns are sorted lexicographically for determinism.
	req := QuerierRequest{
		Table:      "users",
		Rows:       []map[string]any{{"name": "A", "id": float64(1)}, {"name": "B", "id": float64(2)}},
		OnConflict: "do_nothing",
	}
	gotSQL, gotArgs, err := buildInsert(&req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wantSQL := `INSERT INTO "users" ("id", "name") VALUES ($1, $2), ($3, $4) ON CONFLICT DO NOTHING`
	if gotSQL != wantSQL {
		t.Errorf("SQL mismatch:\n got: %s\nwant: %s", gotSQL, wantSQL)
	}
	wantArgs := []any{float64(1), "A", float64(2), "B"}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Errorf("args mismatch: got %#v want %#v", gotArgs, wantArgs)
	}

	if _, _, err := buildInsert(&QuerierRequest{Table: "t"}); err == nil {
		t.Error("expected error on empty rows")
	}
	if _, _, err := buildInsert(&QuerierRequest{Table: "t", Rows: []map[string]any{{"bad;col": 1}}}); err == nil {
		t.Error("expected error on invalid column")
	}
}

func TestBuildUpdate(t *testing.T) {
	// WHERE placeholders must come AFTER the SET parameters.
	req := QuerierRequest{
		Table: "users",
		Set:   map[string]any{"email": "x@y.z", "active": true},
		Where: []Predicate{{Column: "id", Op: "eq", Value: float64(7)}},
	}
	gotSQL, gotArgs, err := buildUpdate(&req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// set columns are sorted: active, email → $1, $2; where → $3
	wantSQL := `UPDATE "users" SET "active" = $1, "email" = $2 WHERE "id" = $3`
	if gotSQL != wantSQL {
		t.Errorf("SQL mismatch:\n got: %s\nwant: %s", gotSQL, wantSQL)
	}
	wantArgs := []any{true, "x@y.z", float64(7)}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Errorf("args mismatch: got %#v want %#v", gotArgs, wantArgs)
	}

	if _, _, err := buildUpdate(&QuerierRequest{Table: "t"}); err == nil {
		t.Error("expected error on empty set")
	}
}

func TestResolveSQL(t *testing.T) {
	raw := "SELECT 1\nFROM t\nWHERE x = 'a''b'"
	b64 := base64.StdEncoding.EncodeToString([]byte(raw))

	tests := []struct {
		name    string
		req     QuerierRequest
		want    string
		wantErr bool
	}{
		{name: "plain default", req: QuerierRequest{SQL: raw}, want: raw},
		{name: "plain explicit", req: QuerierRequest{SQL: raw, Encoding: "plain"}, want: raw},
		{name: "base64 roundtrip", req: QuerierRequest{SQL: b64, Encoding: "base64"}, want: raw},
		{name: "bad base64", req: QuerierRequest{SQL: "!!!notb64!!!", Encoding: "base64"}, wantErr: true},
		{name: "unknown encoding", req: QuerierRequest{SQL: raw, Encoding: "rot13"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.req.resolveSQL()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %q want %q", got, tt.want)
			}
		})
	}
}

func TestBuildOrderBy(t *testing.T) {
	got, err := buildOrderBy([]OrderField{{Column: "a"}, {Column: "b", Dir: "desc"}, {Column: "c", Dir: "asc", Nulls: "first"}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := `"a" ASC, "b" DESC, "c" ASC NULLS FIRST`
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
	if _, err := buildOrderBy([]OrderField{{Column: "a", Dir: "sideways"}}); err == nil {
		t.Error("expected error on bad dir")
	}
	if _, err := buildOrderBy([]OrderField{{Column: "bad;col"}}); err == nil {
		t.Error("expected error on bad column")
	}
}

func TestBuildTruncateSQL(t *testing.T) {
	tests := []struct {
		name    string
		tables  []string
		restart bool
		want    string
	}{
		{"single cascade", []string{"orders"}, false, `TRUNCATE TABLE "orders" CASCADE`},
		{"single restart", []string{"orders"}, true, `TRUNCATE TABLE "orders" RESTART IDENTITY CASCADE`},
		{"multi restart", []string{"orders", "order_items", "users"}, true,
			`TRUNCATE TABLE "orders", "order_items", "users" RESTART IDENTITY CASCADE`},
		{"multi cascade", []string{"a", "b"}, false, `TRUNCATE TABLE "a", "b" CASCADE`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := buildTruncateSQL(tt.tables, tt.restart); got != tt.want {
				t.Errorf("buildTruncateSQL() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestValidateTruncateTables(t *testing.T) {
	if got, err := validateTruncateTables([]string{" orders ", "", "order_items"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	} else if !reflect.DeepEqual(got, []string{"orders", "order_items"}) {
		t.Errorf("got %v", got)
	}
	if _, err := validateTruncateTables([]string{"  ", ""}); err == nil {
		t.Error("expected error on empty list")
	}
	if _, err := validateTruncateTables([]string{"bad name"}); err == nil {
		t.Error("expected error on invalid identifier")
	}
}
