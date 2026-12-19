package scenario

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/assanoff/stend/internal/golden"
)

// The error answers of the scenario pages stay as they are (testdata/golden).
// The workspace has two services, orders and billing, so a request without a
// service names none.
func TestErrorAnswers(t *testing.T) {
	root := t.TempDir()
	for _, svc := range []string{"orders", "billing"} {
		dir := filepath.Join(root, svc, "tests", "01.s")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		test := []byte("GET http://localhost/\nHTTP 200\n")
		if err := os.WriteFile(filepath.Join(dir, "01.a.hurl"), test, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := golden.Routes(New(root).Install)
	const form = "application/x-www-form-urlencoded"
	post := func(name, target, body string) golden.Case {
		return golden.Case{Name: name, Method: http.MethodPost, Target: target,
			ContentType: form, Body: body}
	}

	golden.Answers(t, r, []golden.Case{
		{Name: "edit-no-service", Method: http.MethodGet, Target: "/api/scenario/edit"},
		{Name: "edit-unknown-service", Method: http.MethodGet,
			Target: "/api/scenario/edit?service=payments"},
		{Name: "edit-bad-path", Method: http.MethodGet,
			Target: "/api/scenario/edit?service=orders&path=%2Fetc%2Fx.yaml"},
		{Name: "import-bad-path", Method: http.MethodGet,
			Target: "/api/scenario/import?service=orders&path=x.txt"},
		post("preview-unknown-service", "/api/scenario/preview", "service=payments"),
		post("save-unknown-service", "/api/scenario/save", "service=payments"),
		post("save-bad-name", "/api/scenario/save", "service=orders&name=..%2Fx"),
		post("run-unknown-service", "/api/scenario/run", "service=payments"),
		{Name: "events-unknown-service", Method: http.MethodGet,
			Target: "/api/scenario/events?service=payments&path=x"},
		{Name: "events-bad-path", Method: http.MethodGet,
			Target: "/api/scenario/events?service=orders&path=x"},
		{Name: "save-wrong-method", Method: http.MethodGet, Target: "/api/scenario/save"},
	})
}
