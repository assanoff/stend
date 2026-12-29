package querier

// Unified querier request model. One struct covers every operation; the
// `operation` field selects the execution branch. Values ALWAYS go as `$n`
// parameters — nothing is interpolated into the SQL text; identifiers
// (table/columns/where[].column/order_by[].column) are validated by a regexp
// and quoted.

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The number of rows of a select: without a limit, and at most.
const (
	defaultQueryLimit = 100
	hardQueryLimit    = 2000
)

// QuerierRequest is the unified JSON request model for all operations. Its name
// is a part of the API: the error of a field of a wrong type tells it.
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

// The operations of a request.
const (
	opSelect   = "select"
	opInsert   = "insert"
	opUpdate   = "update"
	opTruncate = "truncate"
	opRaw      = "raw"
)

var identifierRE = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func isValidIdentifier(identifier string) bool {
	return identifierRE.MatchString(identifier)
}

func quoteIdentifier(identifier string) string { return `"` + identifier + `"` }

// quoteIdentifiers returns the quoted identifiers as a comma list.
func quoteIdentifiers(identifiers []string) string {
	quoted := make([]string, 0, len(identifiers))
	for _, id := range identifiers {
		quoted = append(quoted, quoteIdentifier(id))
	}
	return strings.Join(quoted, ", ")
}

// sortedKeys returns the keys of m in order, so the generated SQL is the same
// in every run.
func sortedKeys(m map[string]any) []string {
	return slices.Sorted(maps.Keys(m))
}

// normaliseArg adapts a JSON-decoded value to the pgx driver: an object or an
// array is JSON text again, so callers can write JSONB columns such as
// orders.metadata straight from the request body, and a number is the type that
// keeps its digits.
func normaliseArg(v any) any {
	switch v := v.(type) {
	case json.Number:
		return numberArg(v)
	case []any, map[string]any:
		if b, err := json.Marshal(v); err == nil {
			return string(b)
		}
	}
	return v
}

// numberArg returns the argument for a number: an int64, a float64 for a
// fraction, and the text itself for what neither holds, such as a numeric of
// thirty digits.
func numberArg(n json.Number) any {
	if i, err := n.Int64(); err == nil {
		return i
	}
	if f, err := n.Float64(); err == nil && strings.ContainsAny(n.String(), ".eE") {
		return f
	}
	return n.String()
}

// rawArgs returns the arguments of operation:"raw" for the driver.
func (q *QuerierRequest) rawArgs() []any {
	args := make([]any, len(q.Args))
	for i, v := range q.Args {
		args[i] = normaliseArg(v)
	}
	return args
}

// resolveSQL returns the SQL text for operation:"raw", honouring encoding. A
// blank text is an error.
func (q *QuerierRequest) resolveSQL() (string, error) {
	text, err := q.decodeSQL()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(text) == "" {
		return "", errors.New("sql must not be empty")
	}
	return text, nil
}

func (q *QuerierRequest) decodeSQL() (string, error) {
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
		return nil, errors.New("no valid tables supplied")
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
	restart := ""
	if restartIdentity {
		restart = " RESTART IDENTITY"
	}
	return "TRUNCATE TABLE " + quoteIdentifiers(tables) + restart + " CASCADE"
}

// buildSelect builds SELECT … from the model. It returns the SQL and positional args.
func buildSelect(q *QuerierRequest) (string, []any, error) {
	if !isValidIdentifier(q.Table) {
		return "", nil, fmt.Errorf("invalid table name: %q", q.Table)
	}

	cols := "*"
	if len(q.Columns) > 0 {
		for _, c := range q.Columns {
			if !isValidIdentifier(c) {
				return "", nil, fmt.Errorf("invalid column name: %q", c)
			}
		}
		cols = quoteIdentifiers(q.Columns)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "SELECT %s FROM %s", cols, quoteIdentifier(q.Table))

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
	// bind adds the parameter v and returns its placeholder.
	bind := func(v any) string {
		args = append(args, normaliseArg(v))
		return "$" + strconv.Itoa(argOffset+len(args))
	}

	for _, p := range preds {
		if !isValidIdentifier(p.Column) {
			return "", nil, fmt.Errorf("invalid where column: %q", p.Column)
		}
		col := quoteIdentifier(p.Column)
		op := strings.ToLower(strings.TrimSpace(p.Op))
		if op != "isnull" && op != "isnotnull" && hasNull(p.Value) {
			return "", nil, fmt.Errorf("where op %q on column %q requires a value that is not null: "+
				"a comparison with NULL is never true, use isnull or isnotnull", cmp.Or(op, "eq"), p.Column)
		}
		if sign, ok := comparison(op); ok {
			frags = append(frags, col+" "+sign+" "+bind(p.Value))
			continue
		}

		switch op {
		case "isnull":
			frags = append(frags, col+" IS NULL")
		case "isnotnull":
			frags = append(frags, col+" IS NOT NULL")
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
				placeholders = append(placeholders, bind(v))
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
			frags = append(frags, col+" BETWEEN "+bind(vals[0])+" AND "+bind(vals[1]))
		default:
			return "", nil, fmt.Errorf("unsupported where op: %q on column %q", p.Op, p.Column)
		}
	}

	return strings.Join(frags, joiner), args, nil
}

// hasNull reports whether the value of a predicate is null, or a list with a
// null: NOT IN (1, NULL) is never true either.
func hasNull(v any) bool {
	list, ok := v.([]any)
	return v == nil || ok && slices.Contains(list, nil)
}

// comparison returns the SQL operator of a where op with one value; ok is false
// for the other ops. Without an op a predicate is eq.
func comparison(op string) (sign string, ok bool) {
	switch op {
	case "", "eq":
		return "=", true
	case "neq":
		return "<>", true
	case "lt":
		return "<", true
	case "lte":
		return "<=", true
	case "gt":
		return ">", true
	case "gte":
		return ">=", true
	case "like":
		return "LIKE", true
	case "ilike":
		return "ILIKE", true
	}
	return "", false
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
		frag := quoteIdentifier(f.Column) + " " + dir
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
	fmt.Fprintf(&b, "INSERT INTO %s (%s) VALUES ",
		quoteIdentifier(q.Table), quoteIdentifiers(columns))

	args := make([]any, 0, len(q.Rows)*len(columns))
	for rowIdx, row := range q.Rows {
		if rowIdx > 0 {
			b.WriteString(", ")
		}
		for _, col := range sortedKeys(row) {
			if _, ok := q.Rows[0][col]; !ok {
				return "", nil, fmt.Errorf("row %d has column %q, which row 0 does not", rowIdx, col)
			}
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
			args = append(args, normaliseArg(val))
			fmt.Fprintf(&b, "$%d", len(args))
		}
		b.WriteString(")")
	}

	switch strings.ToLower(strings.TrimSpace(q.OnConflict)) {
	case "":
	case "do_nothing":
		b.WriteString(" ON CONFLICT DO NOTHING")
	default:
		return "", nil, fmt.Errorf(`unsupported on_conflict: %q (expected "do_nothing")`, q.OnConflict)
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
	fmt.Fprintf(&b, "UPDATE %s SET ", quoteIdentifier(q.Table))
	args := make([]any, 0, len(setCols)+len(q.Where))
	for i, col := range setCols {
		if i > 0 {
			b.WriteString(", ")
		}
		args = append(args, normaliseArg(q.Set[col]))
		fmt.Fprintf(&b, "%s = $%d", quoteIdentifier(col), len(args))
	}

	where, whereArgs, err := buildWhere(q.Where, q.Match, len(args))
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
