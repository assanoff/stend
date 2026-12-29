package websocket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/assanoff/stend/internal/core"
)

// command is what a client sends to Centrifugo.
type command struct {
	ID        int       `json:"id"`
	Connect   *struct{} `json:"connect"`
	Subscribe *struct {
		Channel string `json:"channel"`
	} `json:"subscribe"`
}

// centrifugo returns the address of a server that takes every connection, or
// closes it when connect is not empty, and answers a subscription with the
// reply of subscribe, "" for none.
func centrifugo(t *testing.T, connect string, subscribe func(channel string) string) string {
	t.Helper()
	var upgrader websocket.Upgrader
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.Close() }()
		for {
			var c command
			if err := conn.ReadJSON(&c); err != nil {
				return
			}
			reply := ""
			switch {
			case c.Connect != nil && connect != "":
				_ = conn.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(3500, connect), time.Now().Add(time.Second))
				return
			case c.Connect != nil:
				reply = `"connect":{"client":"1","version":"5"}`
			case c.Subscribe != nil:
				reply = subscribe(c.Subscribe.Channel)
			}
			if reply == "" {
				continue
			}
			text := fmt.Sprintf(`{"id":%d,%s}`, c.ID, reply)
			if err := conn.WriteMessage(websocket.TextMessage, []byte(text)); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func newPlugin(t *testing.T, url string) *Plugin {
	t.Helper()
	p := New()
	err := p.Initialize(core.PluginConfig{Config: map[string]any{
		"ws_url": url, "token_secret": "token", "subscription_secret": "subscription"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

// connect posts a connection of user 7 and returns the answer.
func connect(t *testing.T, p *Plugin) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	p.connectHandler(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/api/websocket/connect", strings.NewReader(`{"user_id":7}`)))
	return w
}

// "connected" means that the subscription is on: a message sent at once is not
// lost.
func TestConnect_WaitsForSubscription(t *testing.T) {
	var subscribed atomic.Bool
	p := newPlugin(t, centrifugo(t, "", func(string) string {
		time.Sleep(50 * time.Millisecond) // a Centrifugo that takes its time
		subscribed.Store(true)
		return `"subscribe":{}`
	}))
	if w := connect(t, p); w.Code != http.StatusOK || !subscribed.Load() {
		t.Errorf("got %d %s, subscribed: %v; want 200 after the subscription",
			w.Code, w.Body, subscribed.Load())
	}
}

func TestConnect_Refused(t *testing.T) {
	const unknown = `"error":{"code":102,"message":"unknown channel"}`
	for _, tt := range []struct {
		name, connect, subscribe string
		want                     string // the error of the answer has it
	}{
		{"token", "invalid token", "", "invalid token"},
		{"channel", "", unknown, "failed to subscribe to user#7: "},
		{"channel reason", "", unknown, "unknown channel"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := newPlugin(t, centrifugo(t, tt.connect,
				func(string) string { return tt.subscribe }))
			w := connect(t, p)
			var answer struct{ Error string }
			if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
				t.Fatal(err)
			}
			if w.Code != http.StatusInternalServerError ||
				!strings.Contains(answer.Error, tt.want) {
				t.Errorf("got %d %q, want 500 with %q", w.Code, answer.Error, tt.want)
			}
			if len(p.connections) != 0 {
				t.Errorf("connections = %v, want none", p.connections)
			}
		})
	}
}

// A silent Centrifugo does not hold the request for longer than its client waits.
func TestConnect_Silent(t *testing.T) {
	p := newPlugin(t, centrifugo(t, "", func(string) string { return "" }))
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := p.connect(ctx, 7, "user#7"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("connect = %v, want the end of the context", err)
	}
}

// Of two requests for one user at the same time one is refused, and no
// connection is left without an owner.
func TestConnect_Twice(t *testing.T) {
	both := make(chan struct{})
	var arrived atomic.Int32
	p := newPlugin(t, centrifugo(t, "", func(string) string {
		if arrived.Add(1) == 2 {
			close(both)
		}
		<-both
		return `"subscribe":{}`
	}))
	var wg sync.WaitGroup
	var codes [2]int
	for i := range codes {
		wg.Go(func() { codes[i] = connect(t, p).Code })
	}
	wg.Wait()
	if codes[0]+codes[1] != http.StatusOK+http.StatusConflict {
		t.Errorf("codes = %v, want one 200 and one 409", codes)
	}
}
