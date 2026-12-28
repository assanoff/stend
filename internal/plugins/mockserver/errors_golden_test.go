package mockserver

import (
	"net/http"
	"testing"

	"github.com/assanoff/stend/internal/golden"
	"github.com/assanoff/stend/internal/mock"
)

// The error answers of the mock server's API and of its pages stay as they
// are: the test suites of the projects assert on them (testdata/golden).
func TestErrorAnswers(t *testing.T) {
	p := &Plugin{}
	p.store = mock.NewStore(nil, 0, nil)
	p.admin = &admin{store: p.store}
	p.ui = &ui{store: p.store, status: p.loadStatus, sync: p.syncSourceFile}
	r := golden.Routes(p.Install)
	const api = "/api/mockserver/api"
	const js = "application/json"
	stub := `[{"request":{"method":"GET","path":"/x"},"response":{"status":200}}]`

	golden.Answers(t, r, []golden.Case{
		{Name: "mocks-unknown-id", Method: http.MethodGet, Target: api + "/mocks?id=nope"},
		{Name: "mocks-unknown-session", Method: http.MethodGet,
			Target: api + "/mocks?session=nope"},
		{Name: "add-empty-payload", Method: http.MethodPost, Target: api + "/mocks",
			ContentType: js},
		{Name: "add-bad-payload", Method: http.MethodPost, Target: api + "/mocks",
			ContentType: js, Body: "{"},
		{Name: "update-unknown-mock", Method: http.MethodPut, Target: api + "/mocks/nope",
			ContentType: js, Body: `{"request":{"method":"GET","path":"/x"}}`},
		{Name: "update-bad-media-type", Method: http.MethodPut, Target: api + "/mocks/nope",
			ContentType: "text/plain", Body: stub},
		{Name: "update-bad-json", Method: http.MethodPut, Target: api + "/mocks/nope",
			ContentType: js, Body: "{"},
		{Name: "delete-unknown-mock", Method: http.MethodDelete, Target: api + "/mocks/nope"},
		{Name: "lock-bad-body", Method: http.MethodPost, Target: api + "/mocks/lock",
			ContentType: js, Body: "{"},
		{Name: "history-unknown-session", Method: http.MethodGet,
			Target: api + "/history?session=nope"},
		{Name: "history-summary-unknown-session", Method: http.MethodGet,
			Target: api + "/history/summary?session=nope"},
		{Name: "verify-unknown-session", Method: http.MethodPost,
			Target: api + "/sessions/verify?session=nope"},
		{Name: "rename-bad-json", Method: http.MethodPut, Target: api + "/sessions",
			ContentType: js, Body: "{"},
		{Name: "rename-unknown-session", Method: http.MethodPut, Target: api + "/sessions",
			ContentType: js, Body: `{"id":"nope","name":"x"}`},
		{Name: "export-unknown-session", Method: http.MethodGet,
			Target: api + "/sessions/export?session=nope"},
		{Name: "import-bad-json", Method: http.MethodPost, Target: api + "/sessions/import",
			ContentType: js, Body: "{"},
		{Name: "import-bad-session-id", Method: http.MethodPost,
			Target: api + "/sessions/import", ContentType: js, Body: `[{"id":"../.."}]`},
		{Name: "ui-import-bad-session-id", Method: http.MethodPost,
			Target:      "/api/mockserver/fragments/import",
			ContentType: "application/x-www-form-urlencoded",
			Body:        `payload=[{"id":"../.."}]`},
		{Name: "mocks-wrong-method", Method: http.MethodPatch, Target: api + "/mocks"},
		{Name: "ui-ns-delete-unknown-mock", Method: http.MethodDelete,
			Target: "/api/mockserver/mocks/nope"},
		{Name: "ui-history-detail-no-params", Method: http.MethodGet,
			Target: "/api/mockserver/fragments/history-detail"},
		{Name: "ui-history-detail-unknown-session", Method: http.MethodGet,
			Target: "/api/mockserver/fragments/history-detail?session=nope&id=x"},
		{Name: "ui-lock-unknown-mock", Method: http.MethodPost,
			Target: "/api/mockserver/fragments/mock/nope/lock"},
		{Name: "ui-verify-unknown-session", Method: http.MethodGet,
			Target: "/api/mockserver/fragments/session-verify?session=nope"},
		{Name: "ui-editor-not-a-form", Method: http.MethodPost,
			Target: "/api/mockserver/fragments/mock", ContentType: js, Body: `{"a":1}`},
	})
}
