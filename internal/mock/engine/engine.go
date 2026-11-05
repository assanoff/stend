// Package engine serves the mock port: every request is matched against
// the stubs of the current session, answered, and recorded in the session
// history.
package engine

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"time"

	"github.com/assanoff/stend/internal/mock"
	"github.com/assanoff/stend/internal/mock/codec"
	"github.com/assanoff/stend/internal/mock/script"
)

// Engine statuses: answers the engine sends when it cannot use a stub.
const (
	StatusScriptFailed  = 601
	StatusForwardFailed = 602
	StatusNoMatch       = 666
)

// Messages of the engine statuses.
const (
	msgNoMatch       = "No mock found matching the request"
	msgExceeded      = "Matching mock found but was exceeded"
	msgScriptFailed  = "Error during template engine execution"
	msgForwardFailed = "Error during request redirection"
)

// New returns the handler of the mock port. A panic while answering (for
// example a stub status net/http refuses) yields an empty 500 and no
// history record.
func New(store *mock.Store) http.Handler {
	return guard(&handler{store: store})
}

type handler struct {
	store *mock.Store
}

// sent is what the handler wrote, kept for the history record.
type sent struct {
	status int
	body   []byte
	hit    mock.Hit
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	req := mock.Capture(r)
	claim := h.store.Claim(req)
	out := h.answer(r.Context(), w, req, claim)

	record := &mock.Record{
		Hit:     out.hit,
		Request: *req,
		Response: mock.Outgoing{
			Status:  out.status,
			Body:    mock.ParseBody(plainBody(w.Header(), out.body)),
			Headers: w.Header(),
			Date:    time.Now(),
		},
	}
	if err := h.store.Append(claim.SessionID, record); err != nil {
		slog.Error("History record lost", "session", claim.SessionID, "error", err)
	}
	logExchange(r, out.status, len(out.body), start)
}

// answer writes the response for a claimed (or missing) stub.
func (h *handler) answer(ctx context.Context, w http.ResponseWriter,
	req *mock.Incoming, claim mock.Claim) sent {
	st := claim.Stub
	if st == nil {
		msg := msgNoMatch
		if len(claim.Exceeded) > 0 {
			msg = msgExceeded
		}
		return refuse(w, StatusNoMatch, failure{Message: msg, Nearest: claim.Exceeded,
			Request: req})
	}

	hit := mock.Hit{MockID: st.Meta.ID, MockType: st.Kind()}
	reply := st.Reply
	var err error
	switch hit.MockType {
	case "dynamic":
		if reply, err = script.Render(st.Script, req); err != nil {
			h.store.Release(claim.SessionID, st.Meta.ID)
			out := refuse(w, StatusScriptFailed, failure{
				Message: fmt.Sprintf("%s: %v", msgScriptFailed, err), Request: req})
			out.hit = hit
			return out
		}
	case "proxy":
		if reply, err = forward(st.Forward, req); err != nil {
			h.store.Release(claim.SessionID, st.Meta.ID)
			out := refuse(w, StatusForwardFailed, failure{
				Message: fmt.Sprintf("%s: %v", msgForwardFailed, err), Request: req})
			out.hit = hit
			return out
		}
	}

	for name, list := range reply.Headers {
		for _, item := range list {
			w.Header().Add(name, item)
		}
	}
	if d := reply.Delay.Pick(); d > 0 {
		hit.Delay = d.String()
		pause(ctx, d)
	}
	status := reply.Status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	body := []byte(reply.Body)
	if _, err := w.Write(body); err != nil {
		slog.Warn("Client did not get the whole answer", "error", err)
	}
	return sent{status: status, body: body, hit: hit}
}

// failure is the JSON body of an engine status.
type failure struct {
	Message string `json:"message"`
	// Nearest lists the stubs that matched but used their quota.
	Nearest []*mock.Stub   `json:"nearest,omitempty"`
	Request *mock.Incoming `json:"request"`
}

func refuse(w http.ResponseWriter, status int, f failure) sent {
	body, err := codec.Marshal(f)
	if err != nil {
		slog.Error("Failed to encode engine answer", "error", err)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
	return sent{status: status, body: body}
}

// pause waits for d or until the client goes away.
func pause(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// plainBody returns the body as the client reads it: a gzip-encoded body
// is inflated for the history.
func plainBody(h http.Header, body []byte) []byte {
	if h.Get("Content-Encoding") != "gzip" {
		return body
	}
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		slog.Warn("History keeps a gzip body that does not inflate", "error", err)
		return body
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		slog.Warn("History keeps a gzip body cut short", "error", err)
		return body
	}
	return plain
}

func logExchange(r *http.Request, status, size int, start time.Time) {
	level := slog.LevelInfo
	switch {
	case status >= 500:
		level = slog.LevelError
	case status >= 400:
		level = slog.LevelWarn
	}
	slog.Log(r.Context(), level, "Handled request",
		"method", r.Method,
		"uri", r.RequestURI,
		"host", r.Host,
		"status", status,
		"bytes-out", size,
		"latency", time.Since(start).String(),
	)
}

// guard turns a panic into an empty 500 answer.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				stack := make([]byte, 4<<10)
				stack = stack[:runtime.Stack(stack, false)]
				slog.Error("Mock engine panic", "panic", fmt.Sprint(v),
					"stack", string(stack))
				w.WriteHeader(http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}
