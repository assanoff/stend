// Package templates holds the templ components of the querier page and the
// results they render.
package templates

import "strconv"

// itoa converts an int to a string for templ templates.
func itoa(n int) string { return strconv.Itoa(n) }

// RowsView is a read result (QUERY/select): ordered columns + rows.
type RowsView struct {
	Columns []string
	Rows    [][]string
	Count   int
}

// ExecView is a mutation result (insert/update/truncate/write-raw).
type ExecView struct {
	// Label is the result card title ("ROWS AFFECTED" | "TRUNCATED").
	Label string
	// Value is the human-readable value (row count or table list).
	Value string
}
