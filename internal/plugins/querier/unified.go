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
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/assanoff/skit/dbx"
	"github.com/assanoff/skit/rest"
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
		return nil, fmt.Errorf("empty request body")
	}

	// Plain text: the body is raw SQL (not the JSON model).
	if trimmed[0] != '{' {
		return &QuerierRequest{Operation: opRaw, SQL: string(body)}, nil
	}

	var req QuerierRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, fmt.Errorf("invalid json: %w", err)
	}
	req.Operation = strings.ToLower(strings.TrimSpace(req.Operation))
	if req.Operation == "" {
		return nil, fmt.Errorf("'operation' is required")
	}
	return &req, nil
}

// queryUnifiedHandler serves QUERY /api/querier (read-only).
func (m *Module) queryUnifiedHandler(w http.ResponseWriter, r *http.Request) {
	req, err := decodeRequest(r)
	if err != nil {
		unifiedBadRequest(w, r, err)
		return
	}

	switch req.Operation {
	case opSelect:
		sqlText, args, err := buildSelect(req)
		if err != nil {
			unifiedBadRequest(w, r, err)
			return
		}
		m.runSelect(w, r, sqlText, args)
	case opRaw:
		sqlText, err := req.resolveSQL()
		if err != nil {
			unifiedBadRequest(w, r, err)
			return
		}
		if strings.TrimSpace(sqlText) == "" {
			unifiedBadRequest(w, r, fmt.Errorf("sql must not be empty"))
			return
		}
		m.runSelect(w, r, sqlText, req.Args)
	case opInsert, opUpdate, opTruncate:
		unifiedError(w, r, http.StatusBadRequest,
			fmt.Sprintf("operation %q is a mutation — use POST /api/querier, not QUERY", req.Operation))
	default:
		unifiedBadRequest(w, r, fmt.Errorf("unknown operation: %q", req.Operation))
	}
}

// postUnifiedHandler serves POST /api/querier (mutations + write-raw).
func (m *Module) postUnifiedHandler(w http.ResponseWriter, r *http.Request) {
	req, err := decodeRequest(r)
	if err != nil {
		unifiedBadRequest(w, r, err)
		return
	}

	switch req.Operation {
	case opInsert:
		sqlText, args, err := buildInsert(req)
		if err != nil {
			unifiedBadRequest(w, r, err)
			return
		}
		m.runExec(w, r, sqlText, args)
	case opUpdate:
		sqlText, args, err := buildUpdate(req)
		if err != nil {
			unifiedBadRequest(w, r, err)
			return
		}
		m.runExec(w, r, sqlText, args)
	case opTruncate:
		m.runTruncate(w, r, req.truncateTables(), req.RestartIdentity)
	case opRaw:
		sqlText, err := req.resolveSQL()
		if err != nil {
			unifiedBadRequest(w, r, err)
			return
		}
		if strings.TrimSpace(sqlText) == "" {
			unifiedBadRequest(w, r, fmt.Errorf("sql must not be empty"))
			return
		}
		m.runExec(w, r, sqlText, req.Args)
	case opSelect:
		unifiedError(w, r, http.StatusBadRequest,
			"operation \"select\" is read-only — use QUERY /api/querier, not POST")
	default:
		unifiedBadRequest(w, r, fmt.Errorf("unknown operation: %q", req.Operation))
	}
}

// runSelect runs a read query and returns an array of rows
// ([]byte→string, nil→null).
func (m *Module) runSelect(w http.ResponseWriter, r *http.Request, sqlText string, args []any) {
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()

	rows, err := m.db.QueryContext(ctx, sqlText, args...)
	if err != nil {
		slog.Error("Query execution failed", "error", err, "sql", sqlText)
		unifiedError(w, r, http.StatusInternalServerError, "query execution failed: "+err.Error())
		return
	}
	defer rows.Close()

	result, err := scanRows(rows)
	if err != nil {
		slog.Error("Failed to read rows", "error", err)
		unifiedError(w, r, http.StatusInternalServerError, err.Error())
		return
	}

	_ = rest.Respond(r.Context(), w, rest.JSON(result))
}

// execResponse is the response contract for mutations (insert/update/write-raw).
type execResponse struct {
	Status       string `json:"status"`
	RowsAffected int64  `json:"rows_affected"`
}

// runExec runs mutating SQL and returns {status, rows_affected}.
func (m *Module) runExec(w http.ResponseWriter, r *http.Request, sqlText string, args []any) {
	ctx, cancel := context.WithTimeout(r.Context(), execTimeout)
	defer cancel()

	res, err := m.db.ExecContext(ctx, sqlText, args...)
	if err != nil {
		slog.Error("Exec failed", "error", err, "sql", sqlText)
		unifiedError(w, r, http.StatusInternalServerError, "exec failed: "+err.Error())
		return
	}
	n, _ := res.RowsAffected()
	_ = rest.Respond(r.Context(), w, rest.JSON(execResponse{Status: "ok", RowsAffected: n}))
}

// runTruncate runs `TRUNCATE TABLE … [RESTART IDENTITY] CASCADE` as a single
// statement in a transaction. restartIdentity=true resets SERIAL/BIGSERIAL
// counters (a fast alternative to re-running migrations).
func (m *Module) runTruncate(w http.ResponseWriter, r *http.Request, tables []string, restartIdentity bool) {
	trimmed, err := validateTruncateTables(tables)
	if err != nil {
		unifiedError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), execTimeout)
	defer cancel()

	if err := m.truncate(ctx, trimmed, restartIdentity); err != nil {
		slog.Error("Failed to truncate tables", "error", err, "tables", trimmed)
		unifiedError(w, r, http.StatusInternalServerError, "failed to truncate: "+err.Error())
		return
	}

	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]any{
		"status":           "ok",
		"truncated":        trimmed,
		"restart_identity": restartIdentity,
	}))
}

// truncate runs the TRUNCATE of validated tables in its own transaction.
// TRUNCATE locks every table it empties, CASCADE included, so it can deadlock
// with the service under test; dbx.WithinTran runs it again when Postgres
// picks it as the deadlock victim (40P01).
func (m *Module) truncate(ctx context.Context, tables []string, restartIdentity bool) error {
	return dbx.WithinTran(ctx, slog.Default(), m.db, func(tx *dbx.Tx) error {
		_, err := tx.ExecContext(ctx, buildTruncateSQL(tables, restartIdentity))
		return err
	})
}

// scanRows reads the result into a []map[string]any: []byte→string, nil→null.
func scanRows(rows *sql.Rows) ([]map[string]any, error) {
	columns, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("failed to read columns: %w", err)
	}
	var result []map[string]any
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, fmt.Errorf("failed to scan row: %w", err)
		}
		rowMap := make(map[string]any, len(columns))
		for i, column := range columns {
			switch v := values[i].(type) {
			case nil:
				rowMap[column] = nil
			case []byte:
				// A JSON string holds UTF-8 only: binary bytea bytes become U+FFFD.
				rowMap[column] = strings.ToValidUTF8(string(v), "\uFFFD")
			default:
				rowMap[column] = v
			}
		}
		result = append(result, rowMap)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows iteration failed: %w", err)
	}
	return result, nil
}

func unifiedBadRequest(w http.ResponseWriter, r *http.Request, err error) {
	unifiedError(w, r, http.StatusBadRequest, err.Error())
}

func unifiedError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": msg}, status))
}
