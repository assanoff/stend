package consumer

import (
	"net/http"
	"testing"

	"github.com/assanoff/stend/internal/golden"
)

// The error answers of the consumer's API stay as they are: the test suites of
// the projects assert on them (testdata/golden).
func TestErrorAnswers(t *testing.T) {
	m := &Module{consumers: map[string]*consumerInstance{
		"orders": {config: consumerConfig{Name: "orders"}},
	}}
	r := golden.Routes((&Plugin{module: m}).Install)

	golden.Answers(t, r, []golden.Case{
		{Name: "messages-unknown-consumer", Method: http.MethodGet,
			Target: "/api/consumer/messages?consumer=payments"},
		{Name: "messages-bad-limit", Method: http.MethodGet,
			Target: "/api/consumer/messages?limit=x"},
		{Name: "messages-negative-limit", Method: http.MethodGet,
			Target: "/api/consumer/messages?limit=-1"},
		{Name: "clear-unknown-consumer", Method: http.MethodPost,
			Target: "/api/consumer/clear?consumer=payments"},
		{Name: "messages-wrong-method", Method: http.MethodDelete,
			Target: "/api/consumer/messages"},
		{Name: "unknown-route", Method: http.MethodGet, Target: "/api/consumer/nothing"},
	})
}
