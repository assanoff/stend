package publisher

import (
	"net/http"
	"testing"

	"github.com/assanoff/stend/internal/golden"
)

// The error answers of the publisher's API stay as they are: the test suites of
// the projects assert on them (testdata/golden). Each request is refused before
// anything is published.
func TestErrorAnswers(t *testing.T) {
	r := golden.Routes((&Plugin{module: &Module{}}).Install)
	const js = "application/json"
	publish := func(name, body string) golden.Case {
		return golden.Case{Name: name, Method: http.MethodPost,
			Target: "/api/publisher/publish", ContentType: js, Body: body}
	}

	golden.Answers(t, r, []golden.Case{
		publish("publish-bad-json", "{"),
		publish("publish-trailing-json", `{"exchange":"e"} {}`),
		publish("publish-empty-body", `{}`),
		publish("publish-exchange-not-string", `{"exchange":1}`),
		publish("publish-no-payload", `{"exchange":"e","routing_key":"k"}`),
		publish("publish-no-exchange", `{"routing_key":"k","payload":{}}`),
		{Name: "publish-wrong-method", Method: http.MethodGet, Target: "/api/publisher/publish"},
	})
}
