package querier

// Unified querier request model. One struct covers every operation; the
// `operation` field selects the execution branch. Values ALWAYS go as `$n`
// parameters — nothing is interpolated into the SQL text; identifiers
// (table/columns/where[].column/order_by[].column) are validated by a regexp
// and quoted.

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// QuerierRequest is the unified JSON request model for all operations.
type QuerierRequest struct {
	Operation string `json:"operation"`

	// select / insert / update / truncate
	Table   string       `json:"table"`
	Tables  []string     `json:"tables"` // truncate: several tables (otherwise Table)
	Columns []string     `json:"columns"`
	Where   []Predicate  `json:"where"`
	Match   string       `json:"match"` // all (AND, default) | any (OR)
	OrderBy []OrderField `json:"order_by"`
	Limit   *int         `json:"limit"`  // default 100, max 2000
	Offset  *int         `json:"offset"` // default 0

	// insert
	Rows       []map[string]any `json:"rows"`
	OnConflict string           `json:"on_conflict"` // "" | do_nothing

	// update
	Set map[string]any `json:"set"`

	// truncate
	RestartIdentity bool `json:"restart_identity"` // TRUNCATE … RESTART IDENTITY (resets SERIAL/BIGSERIAL counters)

	// raw
	SQL      string `json:"sql"`
	Encoding string `json:"encoding"` // plain (default) | base64
	Args     []any  `json:"args"`
}

// Predicate is a single where predicate: {column, op, value}.
type Predicate struct {
	Column string `json:"column"`
	Op     string `json:"op"`
	Value  any    `json:"value"`
}

// OrderField is a single order_by entry: {column, dir, nulls}.
type OrderField struct {
	Column string `json:"column"`
	Dir    string `json:"dir"`   // asc (default) | desc
	Nulls  string `json:"nulls"` // first | last | "" (database default)
}

// operations
const (
	opSelect   = "select"
	opInsert   = "insert"
	opUpdate   = "update"
	opTruncate = "truncate"
	opRaw      = "raw"
)

// resolveSQL returns the SQL text for operation:"raw", honouring encoding.
func (q *QuerierRequest) resolveSQL() (string, error) {
	switch strings.ToLower(strings.TrimSpace(q.Encoding)) {
	case "", "plain":
		return q.SQL, nil
	case "base64":
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(q.SQL))
		if err != nil {
			return "", fmt.Errorf("invalid base64 sql: %w", err)
		}
		return string(decoded), nil
	default:
		return "", fmt.Errorf("unsupported encoding: %q (expected plain|base64)", q.Encoding)
	}
}

// truncateTables normalises the truncate table list (Tables or a single Table).
func (q *QuerierRequest) truncateTables() []string {
	if len(q.Tables) > 0 {
		return q.Tables
	}
	if strings.TrimSpace(q.Table) != "" {
		return []string{q.Table}
	}
	return nil
}

// validateTruncateTables trims and validates table names, dropping empty ones.
// It returns an error on an invalid identifier or an empty resulting list.
func validateTruncateTables(tables []string) ([]string, error) {
	trimmed := make([]string, 0, len(tables))
	for _, t := range tables {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if !isValidIdentifier(t) {
			return nil, fmt.Errorf("invalid table name: %s", t)
		}
		trimmed = append(trimmed, t)
	}
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("no valid tables supplied")
	}
	return trimmed, nil
}

// buildTruncateSQL builds a single statement for all tables:
//
//	TRUNCATE TABLE t1, t2 [RESTART IDENTITY] CASCADE
//
// A single multi-table statement (rather than a per-table loop) applies
// RESTART IDENTITY correctly and does not trip over FKs between the listed
// tables. restartIdentity=true resets SERIAL/BIGSERIAL counters (a fast
// alternative to re-running migrations). Identifiers must already be
// validated (validateTruncateTables).
func buildTruncateSQL(tables []string, restartIdentity bool) string {
	quoted := make([]string, 0, len(tables))
	for _, t := range tables {
		quoted = append(quoted, quoteIdentifier(t))
	}
	var b strings.Builder
	b.WriteString("TRUNCATE TABLE ")
	b.WriteString(strings.Join(quoted, ", "))
	if restartIdentity {
		b.WriteString(" RESTART IDENTITY")
	}
	b.WriteString(" CASCADE")
	return b.String()
}

// buildSelect builds SELECT … from the model. It returns the SQL and positional args.
func buildSelect(q *QuerierRequest) (string, []any, error) {
	if !isValidIdentifier(q.Table) {
		return "", nil, fmt.Errorf("invalid table name: %q", q.Table)
	}

	cols := "*"
	if len(q.Columns) > 0 {
		quoted := make([]string, 0, len(q.Columns))
		for _, c := range q.Columns {
			if !isValidIdentifier(c) {
				return "", nil, fmt.Errorf("invalid column name: %q", c)
			}
			quoted = append(quoted, quoteIdentifier(c))
		}
		cols = strings.Join(quoted, ", ")
	}

	var b strings.Builder
	b.WriteString("SELECT ")
	b.WriteString(cols)
	b.WriteString(" FROM ")
	b.WriteString(quoteIdentifier(q.Table))

	where, args, err := buildWhere(q.Where, q.Match, 0)
	if err != nil {
		return "", nil, err
	}
	if where != "" {
		b.WriteString(" WHERE ")
		b.WriteString(where)
	}

	orderBy, err := buildOrderBy(q.OrderBy)
	if err != nil {
		return "", nil, err
	}
	if orderBy != "" {
		b.WriteString(" ORDER BY ")
		b.WriteString(orderBy)
	}

	limit := defaultQueryLimit
	if q.Limit != nil {
		if *q.Limit <= 0 {
			return "", nil, errors.New("'limit' must be a positive integer")
		}
		if *q.Limit > hardQueryLimit {
			return "", nil, fmt.Errorf("'limit' must be less than or equal to %d", hardQueryLimit)
		}
		limit = *q.Limit
	}
	fmt.Fprintf(&b, " LIMIT %d", limit)

	if q.Offset != nil {
		if *q.Offset < 0 {
			return "", nil, errors.New("'offset' must be a non-negative integer")
		}
		fmt.Fprintf(&b, " OFFSET %d", *q.Offset)
	}

	return b.String(), args, nil
}

// buildWhere builds the where fragment (without the leading WHERE) and its args.
// argOffset is the number of placeholders already taken (for update: after the
// SET parameters).
func buildWhere(preds []Predicate, match string, argOffset int) (string, []any, error) {
	if len(preds) == 0 {
		return "", nil, nil
	}

	var joiner string
	switch strings.ToLower(strings.TrimSpace(match)) {
	case "", "all":
		joiner = " AND "
	case "any":
		joiner = " OR "
	default:
		return "", nil, fmt.Errorf("invalid match: %q (expected all|any)", match)
	}

	args := make([]any, 0, len(preds))
	frags := make([]string, 0, len(preds))
	ph := argOffset // number of the last placeholder issued

	next := func() int { ph++; return ph }

	for _, p := range preds {
		if !isValidIdentifier(p.Column) {
			return "", nil, fmt.Errorf("invalid where column: %q", p.Column)
		}
		col := quoteIdentifier(p.Column)
		op := strings.ToLower(strings.TrimSpace(p.Op))
		if op == "" {
			op = "eq"
		}

		switch op {
		case "eq":
			args = append(args, normaliseArg(p.Value))
			frags = append(frags, fmt.Sprintf("%s = $%d", col, next()))
		case "neq":
			args = append(args, normaliseArg(p.Value))
			frags = append(frags, fmt.Sprintf("%s <> $%d", col, next()))
		case "lt", "lte", "gt", "gte":
			sym := map[string]string{"lt": "<", "lte": "<=", "gt": ">", "gte": ">="}[op]
			args = append(args, normaliseArg(p.Value))
			frags = append(frags, fmt.Sprintf("%s %s $%d", col, sym, next()))
		case "isnull":
			frags = append(frags, fmt.Sprintf("%s IS NULL", col))
		case "isnotnull":
			frags = append(frags, fmt.Sprintf("%s IS NOT NULL", col))
		case "like":
			args = append(args, normaliseArg(p.Value))
			frags = append(frags, fmt.Sprintf("%s LIKE $%d", col, next()))
		case "ilike":
			args = append(args, normaliseArg(p.Value))
			frags = append(frags, fmt.Sprintf("%s ILIKE $%d", col, next()))
		case "in", "notin":
			// Classic IN (…) with one parameter per element works reliably through
			// database/sql (unlike `= ANY($1)`, which needs a PG array as driver.Value).
			vals, ok := p.Value.([]any)
			if !ok {
				return "", nil, fmt.Errorf("where op %q on column %q requires an array value", op, p.Column)
			}
			if len(vals) == 0 {
				return "", nil, fmt.Errorf("where op %q on column %q requires a non-empty array", op, p.Column)
			}
			placeholders := make([]string, 0, len(vals))
			for _, v := range vals {
				args = append(args, normaliseArg(v))
				placeholders = append(placeholders, fmt.Sprintf("$%d", next()))
			}
			kw := "IN"
			if op == "notin" {
				kw = "NOT IN"
			}
			frags = append(frags, fmt.Sprintf("%s %s (%s)", col, kw, strings.Join(placeholders, ", ")))
		case "between":
			vals, ok := p.Value.([]any)
			if !ok || len(vals) != 2 {
				return "", nil, fmt.Errorf("where op %q on column %q requires a [lo, hi] pair", op, p.Column)
			}
			args = append(args, normaliseArg(vals[0]), normaliseArg(vals[1]))
			lo := next()
			hi := next()
			frags = append(frags, fmt.Sprintf("%s BETWEEN $%d AND $%d", col, lo, hi))
		default:
			return "", nil, fmt.Errorf("unsupported where op: %q on column %q", p.Op, p.Column)
		}
	}

	return strings.Join(frags, joiner), args, nil
}

// buildOrderBy builds the ORDER BY fragment (without the leading ORDER BY).
func buildOrderBy(fields []OrderField) (string, error) {
	if len(fields) == 0 {
		return "", nil
	}
	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		if !isValidIdentifier(f.Column) {
			return "", fmt.Errorf("invalid order_by column: %q", f.Column)
		}
		var dir string
		switch strings.ToLower(strings.TrimSpace(f.Dir)) {
		case "", "asc":
			dir = "ASC"
		case "desc":
			dir = "DESC"
		default:
			return "", fmt.Errorf("invalid order_by dir for %q: %q (expected asc|desc)", f.Column, f.Dir)
		}
		frag := fmt.Sprintf("%s %s", quoteIdentifier(f.Column), dir)
		switch strings.ToLower(strings.TrimSpace(f.Nulls)) {
		case "":
			// database default
		case "first":
			frag += " NULLS FIRST"
		case "last":
			frag += " NULLS LAST"
		default:
			return "", fmt.Errorf("invalid order_by nulls for %q: %q (expected first|last)", f.Column, f.Nulls)
		}
		parts = append(parts, frag)
	}
	return strings.Join(parts, ", "), nil
}

// buildInsert builds a bulk INSERT from the model (every row has the same set of
// columns; their order is stabilised by sorting the keys). on_conflict: do_nothing.
func buildInsert(q *QuerierRequest) (string, []any, error) {
	if !isValidIdentifier(q.Table) {
		return "", nil, fmt.Errorf("invalid table name: %q", q.Table)
	}
	if len(q.Rows) == 0 {
		return "", nil, errors.New("rows must not be empty")
	}

	columns := sortedKeys(q.Rows[0])
	if len(columns) == 0 {
		return "", nil, errors.New("first row has no columns")
	}
	for _, col := range columns {
		if !isValidIdentifier(col) {
			return "", nil, fmt.Errorf("invalid column name: %q", col)
		}
	}

	var b strings.Builder
	b.WriteString("INSERT INTO ")
	b.WriteString(quoteIdentifier(q.Table))
	b.WriteString(" (")
	for i, col := range columns {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(quoteIdentifier(col))
	}
	b.WriteString(") VALUES ")

	args := make([]any, 0, len(q.Rows)*len(columns))
	ph := 0
	for rowIdx, row := range q.Rows {
		if rowIdx > 0 {
			b.WriteString(", ")
		}
		b.WriteString("(")
		for colIdx, col := range columns {
			val, ok := row[col]
			if !ok {
				return "", nil, fmt.Errorf("row %d missing column %q", rowIdx, col)
			}
			if colIdx > 0 {
				b.WriteString(", ")
			}
			ph++
			fmt.Fprintf(&b, "$%d", ph)
			args = append(args, normaliseArg(val))
		}
		b.WriteString(")")
	}

	switch strings.ToLower(strings.TrimSpace(q.OnConflict)) {
	case "":
	case "do_nothing":
		b.WriteString(" ON CONFLICT DO NOTHING")
	default:
		return "", nil, fmt.Errorf("unsupported on_conflict: %q (expected \"do_nothing\")", q.OnConflict)
	}

	return b.String(), args, nil
}

// buildUpdate builds UPDATE … SET … [WHERE …] from the model. WHERE uses the
// same predicates as select.
func buildUpdate(q *QuerierRequest) (string, []any, error) {
	if !isValidIdentifier(q.Table) {
		return "", nil, fmt.Errorf("invalid table name: %q", q.Table)
	}
	if len(q.Set) == 0 {
		return "", nil, errors.New("set must not be empty")
	}

	setCols := sortedKeys(q.Set)
	for _, col := range setCols {
		if !isValidIdentifier(col) {
			return "", nil, fmt.Errorf("invalid set column: %q", col)
		}
	}

	var b strings.Builder
	b.WriteString("UPDATE ")
	b.WriteString(quoteIdentifier(q.Table))
	b.WriteString(" SET ")

	args := make([]any, 0, len(setCols)+len(q.Where))
	ph := 0
	for i, col := range setCols {
		if i > 0 {
			b.WriteString(", ")
		}
		ph++
		fmt.Fprintf(&b, "%s = $%d", quoteIdentifier(col), ph)
		args = append(args, normaliseArg(q.Set[col]))
	}

	where, whereArgs, err := buildWhere(q.Where, q.Match, ph)
	if err != nil {
		return "", nil, err
	}
	if where != "" {
		b.WriteString(" WHERE ")
		b.WriteString(where)
		args = append(args, whereArgs...)
	}

	return b.String(), args, nil
}
