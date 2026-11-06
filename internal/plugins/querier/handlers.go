package querier

import (
	"fmt"
	"regexp"
	"time"

	"github.com/assanoff/skit/dbx"
	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	defaultQueryLimit = 100
	hardQueryLimit    = 2000
	queryTimeout      = 5 * time.Second
)

var identifierRE = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// Module holds the shared Postgres pool and serves the unified querier contract
// (QUERY/POST /api/querier, see unified.go). Identifier validation/quoting below
// is reused by the SQL builders in model.go.
type Module struct {
	db *dbx.DB
}

func isValidIdentifier(identifier string) bool {
	return identifierRE.MatchString(identifier)
}

func quoteIdentifier(identifier string) string {
	return fmt.Sprintf(`"%s"`, identifier)
}
