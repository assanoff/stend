package querier

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/assanoff/skit/dbx"
)

// statement is what a query of the module sent to the database.
type statement struct {
	sql  string
	args []any
}

// fakeDB is a database that keeps the statements it gets; a read has no rows,
// a write affects one.
type fakeDB struct {
	got []statement
}

func (f *fakeDB) Connect(context.Context) (driver.Conn, error) {
	return &fakeConn{db: f}, nil
}

func (f *fakeDB) Driver() driver.Driver { return nil }

func (f *fakeDB) add(query string, named []driver.NamedValue) {
	st := statement{sql: query}
	for _, v := range named {
		st.args = append(st.args, v.Value)
	}
	f.got = append(f.got, st)
}

type fakeConn struct {
	db *fakeDB
}

func (c *fakeConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.db.add(query, args)
	return noRows{}, nil
}

func (c *fakeConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.db.add(query, args)
	return driver.RowsAffected(1), nil
}

func (c *fakeConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("the module prepares no statement")
}

func (c *fakeConn) Begin() (driver.Tx, error) {
	return nil, errors.New("no transaction is expected")
}

func (c *fakeConn) Close() error { return nil }

type noRows struct{}

func (noRows) Columns() []string         { return []string{"id"} }
func (noRows) Next([]driver.Value) error { return io.EOF }
func (noRows) Close() error              { return nil }

// The form of the UI sends the values of a query along with its text.
func TestUIRunSendsValues(t *testing.T) {
	tests := []struct {
		name string
		form url.Values
		want statement
		page string
	}{
		{
			name: "select",
			form: url.Values{"operation": {"select"}, "table": {"orders"},
				"where": {`[{"column": "id", "value": 7}]`}},
			want: statement{`SELECT * FROM "orders" WHERE "id" = $1 LIMIT 100`,
				[]any{int64(7)}},
			page: "0 rows",
		},
		{
			name: "insert",
			form: url.Values{"operation": {"insert"}, "table": {"orders"},
				"rows": {`[{"id": 7, "status": "paid"}]`}},
			want: statement{`INSERT INTO "orders" ("id", "status") VALUES ($1, $2)`,
				[]any{int64(7), "paid"}},
			page: "ROWS AFFECTED",
		},
		{
			name: "update",
			form: url.Values{"operation": {"update"}, "table": {"orders"},
				"set": {`{"status": "paid"}`}, "where": {`[{"column": "id", "value": 7}]`}},
			want: statement{`UPDATE "orders" SET "status" = $1 WHERE "id" = $2`,
				[]any{"paid", int64(7)}},
			page: "ROWS AFFECTED",
		},
		{
			name: "raw",
			form: url.Values{"mode": {"raw"}, "sql": {"SELECT $1"}, "args": {"[7]"}},
			want: statement{"SELECT $1", []any{int64(7)}},
			page: "0 rows",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeDB{}
			pool := sql.OpenDB(fake)
			t.Cleanup(func() { _ = pool.Close() })
			mux := http.NewServeMux()
			New(dbx.New(pool, "pgx", nil)).Install(func(pattern string, h http.Handler) {
				mux.Handle(pattern, h)
			})

			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
				"/api/querier/ui/run", strings.NewReader(tt.form.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)

			if want := []statement{tt.want}; !reflect.DeepEqual(fake.got, want) {
				t.Errorf("the database got %v, want %v", fake.got, want)
			}
			if !strings.Contains(w.Body.String(), tt.page) {
				t.Errorf("no %q in the answer:\n%s", tt.page, w.Body)
			}
		})
	}
}
