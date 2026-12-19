package hurl

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/assanoff/stend/internal/golden"
)

// The error answers of the Hurl Runner stay as they are: the test suites of
// the projects and the progress of `stend suite` on the host rely on them
// (testdata/golden). The workspace has two services, orders and billing, so a
// request without a service names none.
func TestErrorAnswers(t *testing.T) {
	root := t.TempDir()
	newProject(t, filepath.Join(root, "orders"))
	newProject(t, filepath.Join(root, "billing"))
	p := New(root, "")
	r := golden.Routes(p.Install)
	const js = "application/json"
	post := func(name, target, body string) golden.Case {
		return golden.Case{Name: name, Method: http.MethodPost, Target: target,
			ContentType: js, Body: body}
	}

	golden.Answers(t, r, []golden.Case{
		post("progress-bad-json", "/api/hurl/progress", "{"),
		post("progress-no-run", "/api/hurl/progress", `{"type":"start"}`),
		post("progress-unknown-service", "/api/hurl/progress",
			`{"run":"r1","type":"start","service":"payments","total":1}`),
		post("progress-unknown-step", "/api/hurl/progress",
			`{"run":"r1","type":"pause","service":"orders"}`),
		post("progress-bad-file", "/api/hurl/progress",
			`{"run":"r1","type":"start","service":"orders","files":["/etc/x.hurl"]}`),
		post("save-bad-json", "/api/hurl/save", "{"),
		post("save-no-service", "/api/hurl/save", `{"path":"tests/01.s/01.a.hurl"}`),
		post("save-unknown-service", "/api/hurl/save", `{"service":"payments"}`),
		post("save-bad-path", "/api/hurl/save", `{"service":"orders","path":"/etc/x.hurl"}`),
		post("step-bad-json", "/api/hurl/step", "{"),
		post("step-unknown-service", "/api/hurl/step", `{"service":"payments"}`),
		post("step-bad-path", "/api/hurl/step", `{"service":"orders","path":"x.hurl"}`),
		post("check-bad-json", "/api/hurl/check", "{"),
		post("format-bad-json", "/api/hurl/format", "{"),
		post("vars-bad-json", "/api/hurl/vars", "{"),
		post("vars-bad-suite", "/api/hurl/vars", `{"service":"orders","suite":"../x"}`),
		{Name: "get-vars-unknown-service", Method: http.MethodGet,
			Target: "/api/hurl/vars?service=payments&suite=01.s"},
		{Name: "get-vars-bad-suite", Method: http.MethodGet,
			Target: "/api/hurl/vars?service=orders&suite=..%2Fx"},
		{Name: "suite-unknown-service", Method: http.MethodGet,
			Target: "/api/hurl/suite?service=payments&suite=01.s"},
		{Name: "create-suite-bad-name", Method: http.MethodPost,
			Target: "/api/hurl/suite?service=orders"},
		{Name: "create-file-unknown-service", Method: http.MethodPost,
			Target: "/api/hurl/file?service=payments&suite=01.s"},
		{Name: "report-not-found", Method: http.MethodGet,
			Target: "/api/hurl/report/no-such.html"},
		{Name: "progress-wrong-method", Method: http.MethodGet, Target: "/api/hurl/progress"},
		{Name: "unknown-route", Method: http.MethodGet, Target: "/api/hurl/nothing"},
	})
}
