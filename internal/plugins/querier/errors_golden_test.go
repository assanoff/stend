package querier

import (
	"net/http"
	"testing"

	"github.com/assanoff/stend/internal/golden"
)

// The error answers of the querier stay as they are: the test suites of the
// projects assert on them (testdata/golden). Each request is refused before it
// reaches the database.
func TestErrorAnswers(t *testing.T) {
	r := golden.Routes((&Plugin{}).Install)
	const js = "application/json"
	const form = "application/x-www-form-urlencoded"
	call := func(name, method, body string) golden.Case {
		return golden.Case{Name: name, Method: method, Target: "/api/querier",
			ContentType: js, Body: body}
	}

	golden.Answers(t, r, []golden.Case{
		call("query-empty-body", "QUERY", ""),
		call("query-bad-json", "QUERY", "{"),
		call("query-no-operation", "QUERY", `{"table":"users"}`),
		call("query-unknown-operation", "QUERY", `{"operation":"drop"}`),
		call("query-mutation", "QUERY", `{"operation":"insert","table":"users"}`),
		call("query-bad-table", "QUERY", `{"operation":"select","table":"a;b"}`),
		call("query-empty-sql", "QUERY", `{"operation":"raw","sql":" "}`),
		call("post-select", http.MethodPost, `{"operation":"select","table":"users"}`),
		call("post-bad-truncate", http.MethodPost, `{"operation":"truncate","tables":["a;b"]}`),
		call("post-empty-truncate", http.MethodPost, `{"operation":"truncate"}`),
		call("post-unknown-operation", http.MethodPost, `{"operation":"drop"}`),
		call("post-insert-extra-column", http.MethodPost, `{"operation":"insert","table":"users",`+
			`"rows":[{"id":1},{"id":2,"status":"paid"}]}`),
		call("post-insert-missing-column", http.MethodPost, `{"operation":"insert","table":"users",`+
			`"rows":[{"id":1,"status":"paid"},{"id":2}]}`),
		call("post-misspelled-where", http.MethodPost, `{"operation":"update","table":"users",`+
			`"set":{"status":"x"},"wehre":[{"column":"id","value":1}]}`),
		call("query-misspelled-value", "QUERY", `{"operation":"select","table":"users",`+
			`"where":[{"column":"id","op":"neq","val":1}]}`),
		call("query-null-value", "QUERY", `{"operation":"select","table":"users",`+
			`"where":[{"column":"dt","value":null}]}`),
		call("query-text-after-json", "QUERY", `{"operation":"raw","sql":"SELECT 1"} x`),
		call("wrong-method", http.MethodDelete, ""),
		{Name: "ui-preview-bad-table", Method: http.MethodPost,
			Target: "/api/querier/ui/preview", ContentType: form,
			Body: "operation=select&table=a%3Bb"},
		{Name: "ui-preview-misspelled-value", Method: http.MethodPost,
			Target: "/api/querier/ui/preview", ContentType: form,
			Body: "operation=select&table=users&where=%5B%7B%22column%22%3A%22id%22%2C%22val%22%3A1%7D%5D"},
	})
}
