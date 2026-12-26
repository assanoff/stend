package grpcbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/core"
	"github.com/assanoff/stend/internal/golden"
)

// decode returns the answer of the call in body, which must have status 200.
func decode(t *testing.T, code int, body string) *answer {
	t.Helper()
	a := &answer{}
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", code, body)
	}
	if err := json.Unmarshal([]byte(body), a); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return a
}

func TestCall_Messages(t *testing.T) {
	p := New(startEcho(t, "127.0.0.1:0", reflectionV1).addr, "")
	tests := []struct {
		name, in string
		want     string // the fields of the answer besides emptyMessage
	}{
		{"empty body", "", ""},
		{"spaces", " \n", ""},
		{"proto names", `{"order_id":"a","total_cents":1}`,
			`"orderId":"a","totalCents":"1"`},
		{"int64 as a number", `{"totalCents":7}`, `"totalCents":"7"`},
		{"int64 beyond 2^53", `{"totalCents":"9007199254740993"}`,
			`"totalCents":"9007199254740993"`},
		{"uint64 in a map", `{"counts":{"a":"18446744073709551615"}}`,
			`"counts":{"a":"18446744073709551615"}`},
		{"enum by name", `{"kind":"KIND_TEA"}`, `"kind":"KIND_TEA"`},
		{"enum by number", `{"kind":1}`, `"kind":"KIND_TEA"`},
		{"enum without a name", `{"kind":7}`, `"kind":7`},
		{"bytes", `{"data":"_-8"}`, `"data":"/+8="`},
		{"timestamp", `{"createdAt":"2026-12-27T10:00:00+02:00"}`,
			`"createdAt":"2026-12-27T08:00:00Z"`},
		{"duration", `{"ttl":"1.5s"}`, `"ttl":"1.500s"`},
		{"field mask", `{"mask":"orderId,totalCents"}`,
			`"mask":"orderId,totalCents"`},
		{"struct", `{"extra":{"a":[1,null,{"b":true}]}}`,
			`"extra":{"a":[1,null,{"b":true}]}`},
		{"value", `{"value":[1,"a"]}`, `"value":[1,"a"]`},
		{"wrapper", `{"note":""}`, `"note":""`},
		{"optional", `{"discount":0}`, `"discount":0`},
		{"message", `{"inner":{}}`, `"inner":{"name":""}`},
		{"oneof", `{"cash":false}`, `"cash":false`},
		{"repeated", `{"tags":["a","b"]}`, `"tags":["a","b"]`},
		{"any of the service", `{"any":{"@type":` +
			`"type.googleapis.com/stend.echo.v1.Inner","name":"n"}}`,
			`"any":{"@type":"type.googleapis.com/stend.echo.v1.Inner",` +
				`"name":"n"}`},
		{"any of a well-known type", `{"any":{"@type":` +
			`"type.googleapis.com/google.protobuf.Duration","value":"3s"}}`,
			`"any":{"@type":"type.googleapis.com/google.protobuf.Duration",` +
				`"value":"3s"}`},
		{"any of a standard type", `{"any":{"@type":` +
			`"type.googleapis.com/google.rpc.RequestInfo","requestId":"r"}}`,
			`"any":{"@type":"type.googleapis.com/google.rpc.RequestInfo",` +
				`"requestId":"r","servingData":""}`},
		// no file of the service imports it: one more question
		{"any of another file", `{"any":{"@type":` +
			`"type.googleapis.com/stend.note.v1.Note","text":"t"}}`,
			`"any":{"@type":"type.googleapis.com/stend.note.v1.Note",` +
				`"text":"t"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, body := call(t, p, echoService+"/Say", tt.in)
			a := decode(t, code, body)
			if a.Code != "OK" || a.Message != "" || len(a.Details) > 0 {
				t.Errorf("answer = %s, want OK", body)
			}
			// the fields of want replace those of emptyMessage
			var got, want map[string]any
			for _, part := range []string{emptyMessage, "{" + tt.want + "}"} {
				err := json.Unmarshal([]byte(part), &want)
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := json.Unmarshal(a.Body, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("body = %s\nwant %v", a.Body, want)
			}
		})
	}
}

// The whole answer: its six fields are there also when they are empty.
func TestCall_Answer(t *testing.T) {
	p := New(startEcho(t, "127.0.0.1:0", reflectionV1).addr, "")
	const (
		anyOf = `"@type":"type.googleapis.com/`
		// trailers are as received: gRPC sends the details there too
		refused = `"headers":{},"trailers":{"content-type":` +
			`["application/grpc"],"grpc-status-details-bin":["`
	)
	tests := []struct {
		name, method, in string
		want             string // how the answer begins
	}{
		{"ok", "Fail", ``, `{"code":"OK","message":"","details":[],` +
			`"headers":{"content-type":["application/grpc"]},"trailers":{},` +
			`"body":` + emptyMessage + `}`},
		{"bad request", "Fail", `{"code":3,"message":"bad order","details":[{` +
			anyOf + `google.rpc.BadRequest",` +
			`"fieldViolations":[{"field":"quantity"}]}]}`,
			`{"code":"INVALID_ARGUMENT","message":"bad order","details":[{` +
				anyOf + `google.rpc.BadRequest","fieldViolations":[{` +
				`"field":"quantity","description":"","reason":""}]}],` +
				refused},
		{"a detail of another file", "Fail", `{"code":5,"details":[{` +
			anyOf + `stend.note.v1.Note","text":"t"}]}`,
			`{"code":"NOT_FOUND","message":"","details":[{` +
				anyOf + `stend.note.v1.Note","text":"t"}],` + refused},
		{"a detail nobody knows", "Unknown", `{"orderId":"a"}`,
			`{"code":"ABORTED","message":"","details":[{` +
				anyOf + `no.Such","value":"aGk="}],` + refused},
		{"unknown code", "Fail", `{"code":42,"message":"m"}`,
			`{"code":"42","message":"m","details":[],"headers":{},` +
				`"trailers":{"content-type":["application/grpc"]},` +
				`"body":null}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, body := call(t, p, echoService+"/"+tt.method, tt.in)
			if code != http.StatusOK || !strings.HasPrefix(body, tt.want) {
				t.Errorf("answer = %d %s\nwant 200 %s", code, body, tt.want)
			}
		})
	}
}

// emptyMessage is an empty Message in an answer: default values are written,
// unset messages, wrappers and optional fields are not.
const emptyMessage = `{"orderId":"","totalCents":"0","quantity":0,` +
	`"kind":"KIND_UNSPECIFIED","data":"","tags":[],"counts":{}}`

func TestCall_Metadata(t *testing.T) {
	p := New(startEcho(t, "127.0.0.1:0", reflectionV1).addr, "")
	code, body := call(t, p, echoService+"/Meta", "",
		"x-grpc-meta-x-user", "u1", "X-Grpc-Meta-X-User", "u, 2",
		"x-grpc-meta-x-trace-bin", "AP8=", "x-user", "not metadata")
	a := decode(t, code, body)
	headers := map[string][]string{"content-type": {"application/grpc"},
		"x-user": {"u1", "u, 2"}, "x-trace-bin": {"AP8="}}
	if !reflect.DeepEqual(a.Headers, headers) {
		t.Errorf("headers = %v, want %v", a.Headers, headers)
	}
	trailers := map[string][]string{"x-cost": {"3"}, "x-sum-bin": {"AP8="}}
	if !reflect.DeepEqual(a.Trailers, trailers) {
		t.Errorf("trailers = %v, want %v", a.Trailers, trailers)
	}

	// refused by the client of gRPC, not by the bridge
	code, body = call(t, p, echoService+"/Meta", "", "x-grpc-meta-x-user", "ы")
	if a := decode(t, code, body); a.Code != "INTERNAL" {
		t.Errorf("answer = %s, want code INTERNAL", body)
	}
}

func TestCall_Deadline(t *testing.T) {
	p := New(startEcho(t, "127.0.0.1:0", reflectionV1).addr, "")
	code, body := call(t, p, echoService+"/Wait", "", "x-grpc-timeout", "50ms")
	a := decode(t, code, body)
	if a.Code != "DEADLINE_EXCEEDED" || string(a.Body) != "null" {
		t.Errorf("answer = %s, want DEADLINE_EXCEEDED without a body", body)
	}
}

func TestReadHeaders_Timeout(t *testing.T) {
	tests := []struct {
		value string // empty: no header
		want  time.Duration
	}{
		{"", 10 * time.Second}, {"300ms", 300 * time.Millisecond},
		{"1m", time.Minute}, {"60s", time.Minute},
		{"61s", 0}, {"0", 0}, {"-1s", 0}, {"5", 0}, {"soon", 0},
	}
	for _, tt := range tests {
		h := http.Header{}
		if tt.value != "" {
			h.Set("x-grpc-timeout", tt.value)
		}
		got, _, err := readHeaders(h)
		if got != tt.want || (err != nil) != (tt.want == 0) {
			t.Errorf("x-grpc-timeout %q = %v, %v; want %v", tt.value, got,
				err, tt.want)
		}
	}
}

// A stand recreates the application, and its server goes away during a call or
// between two calls.
func TestCall_Restart(t *testing.T) {
	s := startEcho(t, "127.0.0.1:0", reflectionV1)
	p := New(s.addr, "")
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-s.waiting
		s.Stop()
	}()
	code, body := call(t, p, echoService+"/Wait", "")
	if a := decode(t, code, body); a.Code != "UNAVAILABLE" {
		t.Errorf("stopped during the call: %s, want UNAVAILABLE", body)
	}
	<-stopped

	code, body = call(t, p, echoService+"/Say", "")
	if code != http.StatusBadGateway ||
		!strings.Contains(body, `"connect to `+s.addr+": ") {
		t.Errorf("stopped: %d %s, want 502", code, body)
	}

	startEcho(t, s.addr, reflectionV1)
	code, body = call(t, p, echoService+"/Say", "")
	if a := decode(t, code, body); a.Code != "OK" {
		t.Errorf("started again: %s, want OK", body)
	}
}

// Nothing that is not a plaintext gRPC server gives an answer.
func TestCall_NotGRPC(t *testing.T) {
	http1 := httptest.NewServer(http.NotFoundHandler())
	defer http1.Close()
	overTLS := httptest.NewUnstartedServer(http.NotFoundHandler())
	overTLS.Config.ErrorLog = log.New(io.Discard, "", 0)
	overTLS.StartTLS()
	defer overTLS.Close()
	for name, target := range map[string]string{
		"HTTP/1":  http1.Listener.Addr().String(),
		"TLS":     overTLS.Listener.Addr().String(),
		"no port": "127.0.0.1",
		"a URL":   "https://127.0.0.1:443",
	} {
		t.Run(name, func(t *testing.T) {
			code, body := call(t, New(target, ""), echoService+"/Say", "")
			if code != http.StatusBadGateway ||
				!strings.Contains(body, `"connect to `+target+": ") {
				t.Errorf("answer = %d %s, want 502", code, body)
			}
		})
	}
}

func TestConnect_NoAnswer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0") // nobody accepts
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	conn, err := connect(ctx, l.Addr().String())
	if conn != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("connect = %v, %v; want a deadline exceeded", conn, err)
	}
}

// The errors whose text is stend's own stay as they are: the test suites of the
// projects assert on them (testdata/golden).
func TestErrorAnswers(t *testing.T) {
	p := New(startEcho(t, "127.0.0.1:0", reflectionV1).addr, "")
	silent := New(startEcho(t, "127.0.0.1:0", nil).addr, "")
	tests := []struct {
		name    string
		p       *Plugin
		method  string
		headers []string
	}{
		{"unknown-header", p, "Say", []string{"x-grpc-target", "a:1"}},
		{"unknown-header-no-name", p, "Say", []string{"x-grpc-meta-", "a"}},
		{"bad-timeout", p, "Say", []string{"x-grpc-timeout", "5"}},
		{"bad-binary-metadata", p, "Say", []string{"x-grpc-meta-a-bin", "?"}},
		{"reserved-metadata", p, "Say",
			[]string{"x-grpc-meta-user-agent", "a"}},
		{"reserved-metadata-prefix", p, "Say",
			[]string{"x-grpc-meta-grpc-timeout", "1S"}},
		{"streaming-server", p, "Watch", nil},
		{"streaming-client", p, "Upload", nil},
		{"no-method", p, "say", nil},
		{"no-reflection", silent, "Say", nil},
	}
	check := func(name string, resp *http.Response) {
		data := new(bytes.Buffer)
		if _, err := data.ReadFrom(resp.Body); err != nil {
			t.Fatal(err)
		}
		golden.Check(t, name, golden.Format(resp.StatusCode, resp.Header,
			data.Bytes()))
	}
	for _, tt := range tests {
		check(tt.name, request(t, tt.p, echoService+"/"+tt.method, "",
			tt.headers...))
	}
	check("no-service", request(t, p, "stend.echo.v1.Nope/Say", ""))
	check("not-a-service", request(t, p, "stend.echo.v1.Inner/Say", ""))
	golden.Answers(t, golden.Routes(p.Install), []golden.Case{
		{Name: "wrong-method", Method: http.MethodGet,
			Target: "/api/grpc/" + echoService + "/Say"},
	})
}

// The errors with a text of protobuf: the status and stend's part of it.
func TestCall_Errors(t *testing.T) {
	p := New(startEcho(t, "127.0.0.1:0", reflectionV1).addr, "")
	const notMessage = "the body is not a stend.echo.v1.Message: proto: "
	tests := []struct {
		name, method, in string
		code             int
		want             []string
	}{
		{"unknown field", "Say", `{"nope":1}`, http.StatusBadRequest,
			[]string{notMessage, "nope"}},
		{"unknown any", "Say", `{"any":{"@type":"type.googleapis.com/no.Such"}}`,
			http.StatusBadRequest, []string{notMessage, "no.Such"}},
		{"not JSON", "Say", `{`, http.StatusBadRequest, []string{notMessage}},
		{"two messages", "Say", `{} {}`, http.StatusBadRequest,
			[]string{notMessage}},
		{"too large", "Say", strings.Repeat(" ", maxRequest+1),
			http.StatusBadRequest,
			[]string{"read the request: http: request body too large"}},
		{"unknown any in the answer", "Unknown", ``,
			http.StatusInternalServerError,
			[]string{"write the answer as JSON: ", "no.Such"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, body := call(t, p, echoService+"/"+tt.method, tt.in)
			var got struct{ Error string }
			if err := json.Unmarshal([]byte(body), &got); err != nil {
				t.Fatalf("%v: %s", err, body)
			}
			if code != tt.code {
				t.Errorf("status = %d, want %d", code, tt.code)
			}
			if !strings.HasPrefix(got.Error, tt.want[0]) {
				t.Errorf("error = %q, want prefix %q", got.Error, tt.want[0])
			}
			for _, part := range tt.want[1:] {
				if !strings.Contains(got.Error, part) {
					t.Errorf("error = %q, want %q in it", got.Error, part)
				}
			}
		})
	}
}

func TestPlugin(t *testing.T) {
	var _ core.SkitModule = (*Plugin)(nil)
	if err := New("", "").Initialize(core.PluginConfig{}); err == nil {
		t.Error("a module without a target: no error")
	}
	// the application is not there yet when the sidecar starts
	p := New("127.0.0.1:1", "")
	if err := p.Initialize(core.PluginConfig{}); err != nil {
		t.Error(err)
	}
	if err := p.HealthCheck(); err != nil {
		t.Errorf("health check without a server: %v", err)
	}
	g := p.APIDoc()
	if g.Module != p.Name() || len(g.Routes) != 1 {
		t.Errorf("docs = %+v, want one route of %s", g, p.Name())
	}
}

// BenchmarkCall is a whole call, with its connection and its descriptors: what
// a cache of either would have to beat.
func BenchmarkCall(b *testing.B) {
	addr := startEcho(b, "127.0.0.1:0", reflectionV1).addr
	for name, p := range map[string]*Plugin{
		"reflection": New(addr, ""), "set": New(addr, echoSet)} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				if code, body := call(b, p, echoService+"/Say",
					""); code != http.StatusOK {
					b.Fatal(code, body)
				}
			}
		})
	}
}
