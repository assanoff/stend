package querier

// Querier UI module: a page with "raw SQL" and "structured operation" forms,
// a preview of the resulting SQL and a results panel. The data transport is not
// duplicated — SQL is built by the same builders
// (buildSelect/buildInsert/buildUpdate/resolveSQL) as QUERY/POST /api/querier;
// the UI only renders HTML fragments instead of JSON.

import (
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
func (p *Plugin) pageHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_ = templates.QuerierPage().Render(r.Context(), w)
}

// previewFragment builds the resulting SQL from the form and returns it as text.
func (p *Plugin) previewFragment(r *http.Request) (templ.Component, error) {
	req, write, err := formToRequest(r)
	if err != nil {
		return nil, err
	}
	sqlText, _, _, err := buildForUI(req, write)
	if err != nil {
		return nil, err
	}
	return templates.SQLPreview(sqlText), nil
}

// runFragment runs the query from the form and renders the result (a table of
// rows for reads; rows_affected/truncated for mutations).
func (p *Plugin) runFragment(r *http.Request) (templ.Component, error) {
	req, write, err := formToRequest(r)
	if err != nil {
		return nil, err
	}
	sqlText, args, isRead, err := buildForUI(req, write)
	if err != nil {
		return nil, err
	}

	// truncate is a separate transactional branch.
	if req.Operation == opTruncate {
		if err := p.truncate(r.Context(), req.Tables, false); err != nil {
			return nil, err
		}
		return templates.ExecResult(templates.ExecView{Label: "TRUNCATED", Value: strings.Join(req.Tables, ", ")}), nil
	}

	if isRead {
		columns, rows, err := p.query(r.Context(), sqlText, args)
		if err != nil {
			return nil, err
		}
		return templates.RowsResult(rowsView(columns, rows)), nil
	}

	n, err := p.exec(r.Context(), sqlText, args)
	if err != nil {
		return nil, err
	}
	return templates.ExecResult(templates.ExecView{Label: "ROWS AFFECTED", Value: strconv.FormatInt(n, 10)}), nil
}

// buildForUI builds the SQL for the operation with the values of its $1…$n, and
// reports whether it is a read or a mutation; write says which one operation:raw
// is.
func buildForUI(req *QuerierRequest, write bool) (sqlText string, args []any, isRead bool, err error) {
	switch req.Operation {
	case opSelect:
		sqlText, args, err = buildSelect(req)
		return sqlText, args, true, err
	case opInsert:
		sqlText, args, err = buildInsert(req)
		return sqlText, args, false, err
	case opUpdate:
		sqlText, args, err = buildUpdate(req)
		return sqlText, args, false, err
	case opTruncate:
		tables, err := validateTruncateTables(req.Tables)
		if err != nil {
			return "", nil, false, err
		}
		return buildTruncateSQL(tables, false), nil, false, nil
	case opRaw:
		sqlText, err = req.resolveSQL()
		return sqlText, req.rawArgs(), !write, err
	default:
		return "", nil, false, fmt.Errorf("unknown operation: %q", req.Operation)
	}
}

// formToRequest builds a QuerierRequest from the UI form fields. In raw mode it
// also returns whether the SQL is a write (method=post).
func formToRequest(r *http.Request) (req *QuerierRequest, write bool, err error) {
	if err := r.ParseForm(); err != nil {
		return nil, false, fmt.Errorf("parse form: %w", err)
	}
	field := func(name string) string {
		return strings.TrimSpace(r.FormValue(name))
	}

	if r.FormValue("mode") == "raw" {
		req = &QuerierRequest{
			Operation: opRaw,
			SQL:       r.FormValue("sql"),
			Encoding:  r.FormValue("encoding"), // "base64" if the client encoded it
		}
		if err := decodeField(field("args"), &req.Args); err != nil {
			return nil, false, fmt.Errorf("args: invalid JSON array: %w", err)
		}
		return req, strings.EqualFold(field("method"), "post"), nil
	}

	req = &QuerierRequest{
		Operation:  strings.ToLower(field("operation")),
		Table:      field("table"),
		OnConflict: field("on_conflict"),
		Columns:    splitCSV(field("columns")),
	}
	if req.Operation == opTruncate {
		// several tables as csv in the table field
		req.Tables, req.Table = splitCSV(req.Table), ""
	}
	for _, part := range splitCSV(field("order_by")) {
		col, dir, _ := strings.Cut(part, ".")
		req.OrderBy = append(req.OrderBy, OrderField{Column: strings.TrimSpace(col), Dir: strings.TrimSpace(dir)})
	}
	if l := field("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil {
			return nil, false, fmt.Errorf("limit: expected a number: %w", err)
		}
		req.Limit = &n
	}
	if err := decodeField(field("where"), &req.Where); err != nil {
		return nil, false, fmt.Errorf("where: invalid JSON array of predicates: %w", err)
	}
	if err := decodeField(field("set"), &req.Set); err != nil {
		return nil, false, fmt.Errorf("set: invalid JSON object: %w", err)
	}
	if err := decodeField(field("rows"), &req.Rows); err != nil {
		return nil, false, fmt.Errorf("rows: invalid JSON array: %w", err)
	}
	return req, false, nil
}

// decodeField decodes the JSON text of a form field into v; an empty field
// leaves v as it is.
func decodeField(text string, v any) error {
	if text == "" {
		return nil
	}
	return decodeJSON([]byte(text), v)
}

// rowsView returns the rows of a read as text for the UI.
func rowsView(columns []string, rows [][]any) templates.RowsView {
	view := templates.RowsView{Columns: columns, Count: len(rows)}
	for _, values := range rows {
		cells := make([]string, len(values))
		for i, v := range values {
			cells[i] = cellString(v)
		}
		view.Rows = append(view.Rows, cells)
	}
	return view
}

// cellString renders a cell value: nil→"NULL", []byte→string, otherwise %v.
func cellString(v any) string {
	switch t := v.(type) {
	case nil:
		return "NULL"
	case []byte:
		return string(t)
	default:
		return fmt.Sprint(t)
	}
}

// splitCSV splits csv, trimming spaces and dropping empty elements.
func splitCSV(s string) []string {
	var out []string
	for p := range strings.SplitSeq(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
