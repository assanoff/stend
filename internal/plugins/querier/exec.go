package querier

// Shared write-side helpers for the unified querier contract (see unified.go).
// The SQL builders in model.go rely on sortedKeys for deterministic column
// order and normaliseArg to adapt JSON-decoded values to the pgx driver.

import (
	"encoding/json"
	"sort"
)

// execTimeout is the per-request DB deadline for mutations. Larger than
// queryTimeout because batch INSERTs may carry many rows.
const execTimeout = 15 * 1000000000 // 15s in nanoseconds — kept literal to avoid importing time twice.

// sortedKeys returns the keys of m sorted lexicographically so generated SQL
// is deterministic across runs (Go map iteration order is randomised).
func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// normaliseArg adapts JSON-decoded values to forms the pgx driver accepts:
//   - non-scalar maps/slices are re-encoded as JSON strings (so callers can
//     write JSONB columns like orders.metadata straight from the request
//     body).
//   - everything else (string/bool/number/nil) is passed through unchanged.
func normaliseArg(v any) any {
	switch v.(type) {
	case nil, bool, string, float64, float32, int, int64:
		return v
	case []any, map[string]any:
		b, err := json.Marshal(v)
		if err != nil {
			return v
		}
		return string(b)
	default:
		return v
	}
}
