package mock

import (
	"bytes"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/assanoff/stend/internal/mock/codec"
)

// Record is one request the engine received and the answer it sent.
type Record struct {
	Hit      Hit      `json:"context" yaml:"context"`
	Request  Incoming `json:"request" yaml:"request"`
	Response Outgoing `json:"response" yaml:"response"`
}

// Hit tells which stub answered a request, if any.
type Hit struct {
	MockID   string `json:"mock_id,omitempty" yaml:"mockid"`
	MockType string `json:"mock_type,omitempty" yaml:"mocktype"`
	Delay    string `json:"delay,omitempty" yaml:"delay"`
}

// Incoming is a captured request. Scripts see it as .Request (Go
// templates) or request (Lua), so the field names are part of the script
// API.
type Incoming struct {
	Path        string      `json:"path" yaml:"path"`
	Method      string      `json:"method" yaml:"method"`
	Origin      string      `json:"origin" yaml:"origin"`
	BodyString  string      `json:"body_string" yaml:"body_string"`
	Body        any         `json:"body,omitzero" yaml:"body,omitempty"`
	QueryParams url.Values  `json:"query_params,omitempty" yaml:"query_params,omitempty"`
	Headers     http.Header `json:"headers,omitempty" yaml:"headers,omitempty"`
	Date        time.Time   `json:"date" yaml:"date"`
}

// Outgoing is the answer sent for a recorded request.
type Outgoing struct {
	Status  int         `json:"status" yaml:"status"`
	Body    any         `json:"body,omitzero" yaml:"body,omitempty"`
	Headers http.Header `json:"headers,omitempty" yaml:"headers,omitempty"`
	Date    time.Time   `json:"date" yaml:"date"`
}

// Capture reads r into an Incoming. The body is consumed and replaced, so
// r can still be read. Body holds the parsed JSON object when the body is
// one (null included), otherwise the raw text. The Host header is added to
// the copied headers.
func Capture(r *http.Request) *Incoming {
	var raw []byte
	if r.Body != nil {
		var err error
		if raw, err = io.ReadAll(r.Body); err != nil {
			slog.Warn("Request body cut short", "error", err)
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))

	var body any = string(raw)
	if obj, err := codec.ParseObject(raw); err == nil {
		body = obj
	}

	headers := make(http.Header, len(r.Header)+1)
	for name, list := range r.Header {
		headers[name] = []string{}
		for _, item := range list {
			headers.Add(name, item)
		}
	}
	headers.Add("Host", r.Host)

	return &Incoming{
		Path:        r.URL.EscapedPath(),
		Method:      r.Method,
		Origin:      clientAddr(r),
		BodyString:  string(raw),
		Body:        body,
		QueryParams: r.URL.Query(),
		Headers:     headers,
		Date:        time.Now(),
	}
}

// clientAddr returns the caller address: the last non-blank entry of
// X-Forwarded-For, then of X-Real-Ip, then the host of the remote address.
func clientAddr(r *http.Request) string {
	for _, name := range []string{"X-Forwarded-For", "X-Real-Ip"} {
		hops := strings.Split(r.Header.Get(name), ",")
		for _, hop := range slices.Backward(hops) {
			if hop := strings.TrimSpace(hop); hop != "" {
				return hop
			}
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// ParseBody decodes an answer body for the history: any JSON document,
// otherwise the raw text.
func ParseBody(raw []byte) any {
	if v, err := codec.ParseAny(raw); err == nil {
		return v
	}
	return string(raw)
}
