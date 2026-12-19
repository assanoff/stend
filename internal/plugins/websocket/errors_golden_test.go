package websocket

import (
	"net/http"
	"testing"

	"github.com/assanoff/stend/internal/core"
	"github.com/assanoff/stend/internal/golden"
)

// The error answers of the WebSocket API stay as they are: the test suites of
// the projects assert on them (testdata/golden). User 7 is connected; no
// request reaches Centrifugo.
func TestErrorAnswers(t *testing.T) {
	p := New()
	err := p.Initialize(core.PluginConfig{Config: map[string]any{
		"ws_url":              "ws://127.0.0.1:1/connection/websocket",
		"token_secret":        "token",
		"subscription_secret": "subscription",
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	p.module.connections[7] = &connectionInstance{userID: 7, channel: "user#7"}
	r := golden.Routes(p.Install)
	const js = "application/json"

	golden.Answers(t, r, []golden.Case{
		{Name: "connect-bad-json", Method: http.MethodPost,
			Target: "/api/websocket/connect", ContentType: js, Body: "{"},
		{Name: "connect-no-user", Method: http.MethodPost,
			Target: "/api/websocket/connect", ContentType: js, Body: `{"user_id":0}`},
		{Name: "connect-already-connected", Method: http.MethodPost,
			Target: "/api/websocket/connect", ContentType: js, Body: `{"user_id":7}`},
		{Name: "messages-no-user", Method: http.MethodGet,
			Target: "/api/websocket/messages"},
		{Name: "messages-bad-user", Method: http.MethodGet,
			Target: "/api/websocket/messages?user_id=x"},
		{Name: "messages-not-connected", Method: http.MethodGet,
			Target: "/api/websocket/messages?user_id=8"},
		{Name: "disconnect-no-user", Method: http.MethodDelete,
			Target: "/api/websocket/disconnect"},
		{Name: "disconnect-bad-user", Method: http.MethodDelete,
			Target: "/api/websocket/disconnect?user_id=x"},
		{Name: "disconnect-not-connected", Method: http.MethodDelete,
			Target: "/api/websocket/disconnect?user_id=8"},
		{Name: "connect-wrong-method", Method: http.MethodGet,
			Target: "/api/websocket/connect"},
	})
}
