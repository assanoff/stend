package docker

import (
	"net/http"
	"testing"

	"github.com/assanoff/stend/internal/core"
	"github.com/assanoff/stend/internal/golden"
)

// The error answers of the Docker API stay as they are: the test suites of the
// projects assert on them (testdata/golden). The project stand has a single
// service app, which is not running.
func TestErrorAnswers(t *testing.T) {
	p := New(serve(t, &fakeDocker{state: "exited"}), "stand")
	if err := p.Initialize(core.PluginConfig{}); err != nil {
		t.Fatal(err)
	}
	r := golden.Routes(p.Install)
	const js = "application/json"

	golden.Answers(t, r, []golden.Case{
		{Name: "exec-bad-json", Method: http.MethodPost, Target: "/api/docker/exec",
			ContentType: js, Body: "{"},
		{Name: "exec-no-cmd", Method: http.MethodPost, Target: "/api/docker/exec",
			ContentType: js, Body: `{"service":"app"}`},
		{Name: "exec-unknown-service", Method: http.MethodPost, Target: "/api/docker/exec",
			ContentType: js, Body: `{"service":"db","cmd":["true"]}`},
		{Name: "exec-not-running", Method: http.MethodPost, Target: "/api/docker/exec",
			ContentType: js, Body: `{"service":"app","cmd":["true"]}`},
		{Name: "logs-no-service", Method: http.MethodGet, Target: "/api/docker/logs"},
		{Name: "logs-bad-since", Method: http.MethodGet,
			Target: "/api/docker/logs?service=app&since=yesterday"},
		{Name: "logs-bad-tail", Method: http.MethodGet,
			Target: "/api/docker/logs?service=app&tail=0"},
		{Name: "logs-unknown-service", Method: http.MethodGet,
			Target: "/api/docker/logs?service=db"},
		{Name: "stop-bad-json", Method: http.MethodPost, Target: "/api/docker/stop",
			ContentType: js, Body: "["},
		{Name: "stop-no-service", Method: http.MethodPost, Target: "/api/docker/stop",
			ContentType: js, Body: `{}`},
		{Name: "start-unknown-service", Method: http.MethodPost, Target: "/api/docker/start",
			ContentType: js, Body: `{"service":"db"}`},
		{Name: "exec-wrong-method", Method: http.MethodGet, Target: "/api/docker/exec"},
	})
}
