package querier

// Unified querier transport: a single path /api/querier, where the method
// reflects how safe the operation is —
//   QUERY /api/querier — reads: operation ∈ {select, raw(read-only)} → array of rows;
//   POST  /api/querier — mutations: operation ∈ {insert, update, truncate, raw(write)}
//                        → {status, rows_affected|truncated}.
// The dispatcher routes by operation; a method/operation mismatch → 400.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/assanoff/skit/dbx"
	"github.com/assanoff/skit/rest"

	"github.com/assanoff/stend/internal/core"
)

// decodeRequest reads the body and returns the request model. Two formats:
//   - JSON model — the body starts with '{' (the unified struct with operation);
//   - plain-text raw SQL — any other body: treated as `operation:"raw"` with
//     that SQL (the method decides read/write: QUERY→rows, POST→rows_affected).
//
// Detecting by the first non-whitespace character is more reliable than by
// Content-Type (hurl may not set the header), and valid SQL never starts with '{'.
func decodeRequest(r *http.Request) (*QuerierRequest, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, errors.New("empty request body")
	}

	// Plain text: the body is raw SQL (not the JSON model).
	if trimmed[0] != '{' {
		return &QuerierRequest{Operation: opRaw, SQL: string(body)}, nil
	}

	var req QuerierRequest
	if err := decodeJSON(body, &req); err != nil {
		return nil, fmt.Errorf("invalid json: %w", err)
	}
	req.Operation = strings.ToLower(strings.TrimSpace(req.Operation))
	if req.Operation == "" {
		return nil, errors.New("'operation' is required")
	}
	return &req, nil
}

// decodeJSON decodes one JSON value into v. A field v does not have is an error:
// a misspelled "where" would make an update of some rows one of all. A number
// in a field of any type is a json.Number, which normaliseArg reads: as a
// float64 an id over 2^53 would become another id.
func decodeJSON(data []byte, v any) error {
	// A Decoder takes the first value and leaves the rest: the whole text has
	// to be JSON.
	var whole json.RawMessage
	if err := json.Unmarshal(data, &whole); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(whole))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	return dec.Decode(v)
}

// readHandler serves QUERY /api/querier (read-only).
func (p *Plugin) readHandler(w http.ResponseWriter, r *http.Request) {
	req, err := decodeRequest(r)
	if err != nil {
		badRequest(w, r, err)
		return
	}

	var sqlText string
	var args []any
	switch req.Operation {
	case opSelect:
		sqlText, args, err = buildSelect(req)
	case opRaw:
		args = req.rawArgs()
		sqlText, err = req.resolveSQL()
	case opInsert, opUpdate, opTruncate:
		err = fmt.Errorf("operation %q is a mutation — use POST /api/querier, not QUERY", req.Operation)
	default:
		err = fmt.Errorf("unknown operation: %q", req.Operation)
	}
	if err != nil {
		badRequest(w, r, err)
		return
	}

	columns, rows, err := p.query(r.Context(), sqlText, args)
	if err != nil {
		slog.Error("Query execution failed", "error", err, "sql", sqlText)
		core.RespondError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	_ = rest.Respond(r.Context(), w, rest.JSON(rowObjects(columns, rows)))
}

// writeHandler serves POST /api/querier (mutations + write-raw).
func (p *Plugin) writeHandler(w http.ResponseWriter, r *http.Request) {
	req, err := decodeRequest(r)
	if err != nil {
		badRequest(w, r, err)
		return
	}

	var sqlText string
	var args []any
	switch req.Operation {
	case opInsert:
		sqlText, args, err = buildInsert(req)
	case opUpdate:
		sqlText, args, err = buildUpdate(req)
	case opTruncate:
		p.truncateHandler(w, r, req)
		return
	case opRaw:
		args = req.rawArgs()
		sqlText, err = req.resolveSQL()
	case opSelect:
		err = errors.New(`operation "select" is read-only — use QUERY /api/querier, not POST`)
	default:
		err = fmt.Errorf("unknown operation: %q", req.Operation)
	}
	if err != nil {
		badRequest(w, r, err)
		return
	}

	n, err := p.exec(r.Context(), sqlText, args)
	if err != nil {
		slog.Error("Exec failed", "error", err, "sql", sqlText)
		core.RespondError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	_ = rest.Respond(r.Context(), w, rest.JSON(execResponse{Status: "ok", RowsAffected: n}))
}

// execResponse is the response contract for mutations (insert/update/write-raw).
type execResponse struct {
	Status       string `json:"status"`
	RowsAffected int64  `json:"rows_affected"`
}

// truncateHandler empties the tables of req and answers with their names.
func (p *Plugin) truncateHandler(w http.ResponseWriter, r *http.Request, req *QuerierRequest) {
	tables, err := validateTruncateTables(req.truncateTables())
	if err != nil {
		badRequest(w, r, err)
		return
	}
	if err := p.truncate(r.Context(), tables, req.RestartIdentity); err != nil {
		slog.Error("Failed to truncate tables", "error", err, "tables", tables)
		core.RespondError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]any{
		"status":           "ok",
		"truncated":        tables,
		"restart_identity": req.RestartIdentity,
	}))
}

func badRequest(w http.ResponseWriter, r *http.Request, err error) {
	core.RespondError(w, r, http.StatusBadRequest, err.Error())
}

// query runs a read query and returns its columns and rows, the values of a row
// in the order of the columns.
func (p *Plugin) query(ctx context.Context, sqlText string, args []any) ([]string, [][]any, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()

	rows, err := p.db.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("run the query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	columns, err := rows.Columns()
	if err != nil {
		return nil, nil, fmt.Errorf("read the columns: %w", err)
	}
	var result [][]any
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, nil, fmt.Errorf("scan a row: %w", err)
		}
		result = append(result, values)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("read the rows: %w", err)
	}
	return columns, result, nil
}

// exec runs mutating SQL and returns the number of rows it affected.
func (p *Plugin) exec(ctx context.Context, sqlText string, args []any) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()

	res, err := p.db.ExecContext(ctx, sqlText, args...)
	if err != nil {
		return 0, fmt.Errorf("run the statement: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count the affected rows: %w", err)
	}
	return n, nil
}

// truncate runs the TRUNCATE of validated tables as a single statement in its
// own transaction. TRUNCATE locks every table it empties, CASCADE included, so
// it can deadlock with the service under test; dbx.WithinTran runs it again
// when Postgres picks it as the deadlock victim (40P01).
func (p *Plugin) truncate(ctx context.Context, tables []string, restartIdentity bool) error {
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()

	err := dbx.WithinTran(ctx, slog.Default(), p.db, func(tx *dbx.Tx) error {
		_, err := tx.ExecContext(ctx, buildTruncateSQL(tables, restartIdentity))
		return err
	})
	if err != nil {
		return fmt.Errorf("truncate the tables: %w", err)
	}
	return nil
}

// rowObjects returns rows as the objects of the answer, keyed by columns; nil,
// null in JSON, when there are none.
func rowObjects(columns []string, rows [][]any) []map[string]any {
	var objects []map[string]any
	for _, values := range rows {
		object := make(map[string]any, len(columns))
		for i, column := range columns {
			object[column] = values[i]
			if b, ok := values[i].([]byte); ok {
				// A JSON string holds UTF-8 only: binary bytea bytes become U+FFFD.
				object[column] = strings.ToValidUTF8(string(b), "\uFFFD")
			}
		}
		objects = append(objects, object)
	}
	return objects
}
