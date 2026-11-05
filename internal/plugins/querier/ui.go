package querier

// Querier UI module: a page with "raw SQL" and "structured operation" forms,
// a preview of the resulting SQL and a results panel. The data transport is not
// duplicated — SQL is built by the same builders
// (buildSelect/buildInsert/buildUpdate/resolveSQL) as QUERY/POST /api/querier;
// the UI only renders HTML fragments instead of JSON.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"github.com/assanoff/stend/internal/plugins/querier/templates"
)

// uiHandle adapts a handler that renders a templ component to http.Handler:
// on error it returns an ErrorBox fragment (200) so htmx shows the text in the panel.
func uiHandle(fn func(*http.Request) (templ.Component, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		comp, err := fn(r)
		if err != nil {
			comp = templates.ErrorBox(err.Error())
		}
		w.Header().Set("Content-Type", "text/html; charset=UTF-8")
		_ = comp.Render(r.Context(), w)
	})
}

// pageHandler serves the querier page (GET /api/querier).
func (m *Module) pageHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_ = templates.QuerierPage().Render(r.Context(), w)
}

// previewFragment builds the resulting SQL from the form and returns it as text.
func (m *Module) previewFragment(r *http.Request) (templ.Component, error) {
	req, method, err := formToRequest(r)
	if err != nil {
		return nil, err
	}
	sqlText, _, err := buildForUI(req, method)
	if err != nil {
		return nil, err
	}
	return templates.SQLPreview(sqlText), nil
}

// runFragment runs the query from the form and renders the result (a table of
// rows for reads; rows_affected/truncated for mutations).
func (m *Module) runFragment(r *http.Request) (templ.Component, error) {
	req, method, err := formToRequest(r)
	if err != nil {
		return nil, err
	}
	sqlText, isRead, err := buildForUI(req, method)
	if err != nil {
		return nil, err
	}

	// truncate is a separate transactional branch.
	if req.Operation == opTruncate {
		tables := req.truncateTables()
		if err := m.execTruncate(r.Context(), tables, req.RestartIdentity); err != nil {
			return nil, err
		}
		label := "TRUNCATED"
		if req.RestartIdentity {
			label = "TRUNCATED (restart identity)"
		}
		return templates.ExecResult(templates.ExecView{Label: label, Value: strings.Join(tables, ", ")}), nil
	}

	if isRead {
		view, err := m.selectRows(r.Context(), sqlText, req.Args)
		if err != nil {
			return nil, err
		}
		return templates.RowsResult(view), nil
	}

	n, err := m.execRows(r.Context(), sqlText, req.Args)
	if err != nil {
		return nil, err
	}
	return templates.ExecResult(templates.ExecView{Label: "ROWS AFFECTED", Value: strconv.FormatInt(n, 10)}), nil
}

// buildForUI builds the SQL for the operation and reports whether it is a read
// or a mutation. method ("query"|"post") distinguishes read/write only for
// operation:raw.
func buildForUI(req *QuerierRequest, method string) (sqlText string, isRead bool, err error) {
	switch req.Operation {
	case opSelect:
		s, _, e := buildSelect(req)
		return s, true, e
	case opInsert:
		s, _, e := buildInsert(req)
		return s, false, e
	case opUpdate:
		s, _, e := buildUpdate(req)
		return s, false, e
	case opTruncate:
		tables := req.truncateTables()
		if len(tables) == 0 {
			return "", false, fmt.Errorf("truncate: no table given")
		}
		quoted := make([]string, len(tables))
		for i, t := range tables {
			if !isValidIdentifier(strings.TrimSpace(t)) {
				return "", false, fmt.Errorf("invalid table name: %q", t)
			}
			quoted[i] = quoteIdentifier(strings.TrimSpace(t))
		}
		return "TRUNCATE TABLE " + strings.Join(quoted, ", ") + " CASCADE", false, nil
	case opRaw:
		s, e := req.resolveSQL()
		if e != nil {
			return "", false, e
		}
		if strings.TrimSpace(s) == "" {
			return "", false, fmt.Errorf("sql must not be empty")
		}
		return s, method != "post", nil
	default:
		return "", false, fmt.Errorf("unknown operation: %q", req.Operation)
	}
}

// formToRequest builds a QuerierRequest from the UI form fields. It also
// returns method ("query"|"post") for raw mode.
func formToRequest(r *http.Request) (*QuerierRequest, string, error) {
	if err := r.ParseForm(); err != nil {
		return nil, "", fmt.Errorf("parse form: %w", err)
	}
	req := &QuerierRequest{}

	if r.FormValue("mode") == "raw" {
		req.Operation = opRaw
		req.SQL = r.FormValue("sql")
		req.Encoding = r.FormValue("encoding") // "base64" if the client encoded it
		if a := strings.TrimSpace(r.FormValue("args")); a != "" {
			if err := json.Unmarshal([]byte(a), &req.Args); err != nil {
				return nil, "", fmt.Errorf("args: invalid JSON array: %w", err)
			}
		}
		method := strings.ToLower(strings.TrimSpace(r.FormValue("method")))
		if method != "post" {
			method = "query"
		}
		return req, method, nil
	}

	// structured
	req.Operation = strings.ToLower(strings.TrimSpace(r.FormValue("operation")))
	req.Table = strings.TrimSpace(r.FormValue("table"))
	req.OnConflict = strings.TrimSpace(r.FormValue("on_conflict"))

	if cols := strings.TrimSpace(r.FormValue("columns")); cols != "" {
		req.Columns = splitCSV(cols)
	}
	// truncate: several tables as csv in the table field.
	if req.Operation == opTruncate {
		req.Tables = splitCSV(r.FormValue("table"))
		req.Table = ""
	}
	if ob := strings.TrimSpace(r.FormValue("order_by")); ob != "" {
		for _, part := range splitCSV(ob) {
			col, dir, _ := strings.Cut(part, ".")
			req.OrderBy = append(req.OrderBy, OrderField{Column: strings.TrimSpace(col), Dir: strings.TrimSpace(dir)})
		}
	}
	if l := strings.TrimSpace(r.FormValue("limit")); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil {
			return nil, "", fmt.Errorf("limit: expected a number: %w", err)
		}
		req.Limit = &n
	}
	if wh := strings.TrimSpace(r.FormValue("where")); wh != "" {
		if err := json.Unmarshal([]byte(wh), &req.Where); err != nil {
			return nil, "", fmt.Errorf("where: invalid JSON array of predicates: %w", err)
		}
	}
	if set := strings.TrimSpace(r.FormValue("set")); set != "" {
		if err := json.Unmarshal([]byte(set), &req.Set); err != nil {
			return nil, "", fmt.Errorf("set: invalid JSON object: %w", err)
		}
	}
	if rows := strings.TrimSpace(r.FormValue("rows")); rows != "" {
		if err := json.Unmarshal([]byte(rows), &req.Rows); err != nil {
			return nil, "", fmt.Errorf("rows: invalid JSON array: %w", err)
		}
	}
	return req, "query", nil
}

// selectRows runs a read and returns ordered columns+rows for the UI.
func (m *Module) selectRows(ctx context.Context, sqlText string, args []any) (templates.RowsView, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()

	rows, err := m.db.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return templates.RowsView{}, fmt.Errorf("query execution failed: %w", err)
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return templates.RowsView{}, fmt.Errorf("failed to read columns: %w", err)
	}
	view := templates.RowsView{Columns: cols}
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return templates.RowsView{}, fmt.Errorf("failed to scan row: %w", err)
		}
		cells := make([]string, len(cols))
		for i := range values {
			cells[i] = cellString(values[i])
		}
		view.Rows = append(view.Rows, cells)
	}
	if err := rows.Err(); err != nil {
		return templates.RowsView{}, fmt.Errorf("rows iteration failed: %w", err)
	}
	view.Count = len(view.Rows)
	return view, nil
}

// execRows runs mutating SQL and returns rows_affected.
func (m *Module) execRows(ctx context.Context, sqlText string, args []any) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	res, err := m.db.ExecContext(ctx, sqlText, args...)
	if err != nil {
		return 0, fmt.Errorf("exec failed: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// execTruncate runs `TRUNCATE TABLE … [RESTART IDENTITY] CASCADE` as a single
// statement in a transaction (restartIdentity=true → resets SERIAL/BIGSERIAL).
func (m *Module) execTruncate(ctx context.Context, tables []string, restartIdentity bool) error {
	trimmed, err := validateTruncateTables(tables)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	if _, err := tx.ExecContext(ctx, buildTruncateSQL(trimmed, restartIdentity)); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("failed to truncate: %w", err)
	}
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	return nil
}

// cellString renders a cell value: nil→"NULL", []byte→string, otherwise %v.
func cellString(v any) string {
	switch t := v.(type) {
	case nil:
		return "NULL"
	case []byte:
		return string(t)
	case string:
		return t
	default:
		return fmt.Sprintf("%v", t)
	}
}

// splitCSV splits csv, trimming spaces and dropping empty elements.
func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
