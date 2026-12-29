package engine

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go.yaml.in/yaml/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/encoding/gzip"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/assanoff/stend/internal/grpctypes"
	"github.com/assanoff/stend/internal/mock"
)

const getPrice = "/prices.v1.Prices/Get"

// The rules of docs/sidecar.md, "gRPC upstreams".
const priceRules = `
- request:
    path: /prices.v1.Prices/Get
  response:
    body: '{"priceCents": "45000", "currency": "KZT"}'
- request:
    path: /prices.v1.Prices/Get
    body: { sku: unicorn }
  response:
    headers: { grpc-status: NOT_FOUND, grpc-message: no such product }
    body: |
      [{"@type": "type.googleapis.com/google.rpc.BadRequest",
        "fieldViolations": [{"field": "sku", "description": "unknown"}]}]
- request:
    path: /prices.v1.Prices/Get
    headers: { Authorization: Bearer secret }
    body:
      sku: gold-tea
      deliverTo.city: Almaty
      lines[0].quantity: { matcher: ShouldMatch, value: "^[1-9]$" }
  response:
    headers: { x-request-id: r-42 }
    body: '{"priceCents": "99000", "validUntil": "2026-12-31T00:00:00Z"}'
    delay: 50ms
`

// ruleStore returns a store with the rules of a mocks file.
func ruleStore(t *testing.T, rules string) *mock.Store {
	t.Helper()
	var stubs []*mock.Stub
	if err := yaml.Unmarshal([]byte(rules), &stubs); err != nil {
		t.Fatal(err)
	}
	return newStore(t, stubs...)
}

// mockPort serves h on l the way the plugin does, until the test ends.
func mockPort(t *testing.T, h http.Handler, l net.Listener) *http.Server {
	t.Helper()
	p := &http.Protocols{}
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	srv := &http.Server{Handler: h, Protocols: p, ReadHeaderTimeout: time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(l)
	}()
	t.Cleanup(func() {
		_ = srv.Close()
		<-done
	})
	return srv
}

// dial returns a client of the mock port behind l.
func dial(t *testing.T, l net.Listener) *grpc.ClientConn {
	t.Helper()
	options := []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials())}
	if memory, ok := l.(*bufconn.Listener); ok {
		options = append(options, grpc.WithContextDialer(
			func(ctx context.Context, _ string) (net.Conn, error) {
				return memory.DialContext(ctx)
			}))
	}
	conn, err := grpc.NewClient("passthrough:///"+l.Addr().String(), options...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func loopback(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// startCalls serves store on a loopback port, with the types of testdata, and
// returns a client.
func startCalls(t *testing.T, store *mock.Store) *grpc.ClientConn {
	t.Helper()
	l := loopback(t)
	mockPort(t, New(store, grpctypes.FromDir("testdata")), l)
	return dial(t, l)
}

// invoke calls Get of the prices service, whose messages are JSON here.
func invoke(ctx context.Context, t *testing.T, conn *grpc.ClientConn,
	message string, options ...grpc.CallOption) (string, error) {
	t.Helper()
	find := grpctypes.FromDir("testdata")
	method, files, err := grpctypes.FindMethod(find, "prices.v1.Prices", "Get")
	if err != nil {
		t.Fatal(err)
	}
	types := grpctypes.Types{Types: dynamicpb.NewTypes(files), Find: find}
	in := dynamicpb.NewMessage(method.Input())
	if err := types.Unmarshal([]byte(message), in); err != nil {
		t.Fatal(err)
	}
	out := dynamicpb.NewMessage(method.Output())
	if err := conn.Invoke(ctx, getPrice, in, out, options...); err != nil {
		return "", err
	}
	answer, err := types.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(answer), nil
}

// lastRecord returns the newest record of the current session.
func lastRecord(t *testing.T, s *mock.Store) *mock.Record {
	t.Helper()
	history, err := s.History(s.CurrentID())
	if err != nil || len(history) == 0 {
		t.Fatalf("history = %v, %v, want a record", history, err)
	}
	return history[len(history)-1]
}

func TestCall_Rules(t *testing.T) {
	s := ruleStore(t, priceRules)
	conn := startCalls(t, s)

	got, err := invoke(t.Context(), t, conn, `{"sku": "tea"}`)
	if want := `{"priceCents":"45000","currency":"KZT"}`; err != nil ||
		got != want {
		t.Errorf("the plain answer = %s, %v, want %s", got, err, want)
	}

	_, err = invoke(t.Context(), t, conn, `{"sku": "unicorn"}`)
	st := status.Convert(err)
	if st.Code() != codes.NotFound || st.Message() != "no such product" ||
		len(st.Details()) != 1 ||
		!strings.Contains(st.Proto().String(), "unknown") {
		t.Errorf("status = %v, want NOT_FOUND with its details", st.Proto())
	}
	r := lastRecord(t, s)
	if r.Response.Status != http.StatusOK ||
		r.Response.Headers.Get("Grpc-Status") != "NOT_FOUND" {
		t.Errorf("record of a refused call = %+v, want 200 with grpc-status",
			r.Response)
	}

	ctx := metadata.AppendToOutgoingContext(t.Context(), "authorization",
		"Bearer secret")
	var header metadata.MD
	got, err = invoke(ctx, t, conn, `{"sku": "gold-tea",
		"deliverTo": {"city": "Almaty"}, "lines": [{"quantity": 3}]}`,
		grpc.Header(&header))
	want := `{"priceCents":"99000","currency":"CURRENCY_UNSPECIFIED",` +
		`"validUntil":"2026-12-31T00:00:00Z"}`
	if err != nil || got != want {
		t.Errorf("the chosen rule = %s, %v, want %s", got, err, want)
	}
	if v := header.Get("x-request-id"); !slices.Equal(v, []string{"r-42"}) {
		t.Errorf("x-request-id = %v, want r-42", v)
	}
	if d := lastRecord(t, s).Hit.Delay; d != "50ms" {
		t.Errorf("delay = %q, want 50ms", d)
	}
}

func TestCall_Answers(t *testing.T) {
	const empty = `{"priceCents":"0","currency":"CURRENCY_UNSPECIFIED"}`
	tests := []struct {
		name string
		rule string // what follows request
		want string // the message
		code codes.Code
		text string // the message of the status
	}{
		{"no body", `response: {}`, empty, codes.OK, ""},
		{"status OK", `response: { headers: { grpc-status: OK } }`, empty,
			codes.OK, ""},
		{"HTTP status 200", `response: { status: 200 }`, empty, codes.OK, ""},
		{"a number", `response: { headers: { grpc-status: 14 } }`, "",
			codes.Unavailable, ""},
		{"a message cut at its commas", `response: { headers: {
			grpc-status: ABORTED, grpc-message: [one, two] } }`, "",
			codes.Aborted, "one, two"},
		{"a template", `dynamic_response:
      engine: go_template_json
      script: '{"body": {"priceCents": "{{ .Request.Body.quantity }}"}}'`,
			`{"priceCents":"3","currency":"CURRENCY_UNSPECIFIED"}`,
			codes.OK, ""},
		{"an error of a template", `dynamic_response:
      engine: go_template_json
      script: '{"headers": {"grpc-status": "NOT_FOUND",
        "grpc-message": "no {{ .Request.Body.sku }}"}}'`, "",
			codes.NotFound, "no tea"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := ruleStore(t, "- request: { path: "+getPrice+" }\n  "+
				strings.ReplaceAll(tt.rule, "\t", " "))
			got, err := invoke(t.Context(), t, startCalls(t, s),
				`{"sku": "tea", "quantity": 3}`)
			st := status.Convert(err)
			if got != tt.want || st.Code() != tt.code || st.Message() != tt.text {
				t.Errorf("answer = %s, %v, want %s, %v %q", got, err, tt.want,
					tt.code, tt.text)
			}
		})
	}
}

// The mock itself has no answer: the client gets a code, the history a status
// over 600, and the stub keeps its quota.
func TestCall_Failures(t *testing.T) {
	const rule = "- request: { path: " + getPrice + " }\n" +
		"  context: { times: 1 }\n  "
	tests := []struct {
		name   string
		rules  string
		method string // getPrice when empty
		code   codes.Code
		status int
		want   string // in the message, after the method
	}{
		{"no rule", "", "", codes.Unimplemented, StatusNoMatch, msgNoMatch},
		{"a script that fails", rule + `dynamic_response:
    { engine: go_template_json, script: "{{ fail }}" }`, "", codes.Internal,
			StatusScriptFailed, msgScriptFailed},
		{"no such service", "", "/prices.v2.Prices/Get", codes.Internal,
			StatusCallFailed, "service prices.v2.Prices: not found in the " +
				"descriptor sets testdata/*.binpb"},
		{"no such method", "", "/prices.v1.Prices/get", codes.Internal,
			StatusCallFailed, "it has Get, Watch"},
		{"a streaming method", "", "/prices.v1.Prices/Watch", codes.Internal,
			StatusCallFailed, "a streaming method"},
		{"an unknown field", rule + `response: { body: '{"prise": 1}' }`, "",
			codes.Internal, StatusCallFailed, "the body of the mock is not a " +
				`prices.v1.GetReply: proto: (line 1:2): unknown field "prise"`},
		{"details that are no list", rule + `response:
    { headers: { grpc-status: ABORTED }, body: '{"error": "x"}' }`, "",
			codes.Internal, StatusCallFailed, "not a list of the details"},
		{"a bad grpc-status", rule + `response:
    { headers: { grpc-status: NOT_FOUN } }`, "", codes.Internal,
			StatusCallFailed, "grpc-status NOT_FOUN: want a name"},
		{"an unknown grpc header", rule + `response:
    { headers: { grpc-code: NOT_FOUND } }`, "", codes.Internal,
			StatusCallFailed, "header Grpc-Code: want grpc-status"},
		{"an HTTP status", rule + `response: { status: 404 }`, "",
			codes.Internal, StatusCallFailed, "the HTTP status 404"},
		{"a proxy", rule + `proxy: { host: "http://127.0.0.1:1" }`, "",
			codes.Internal, StatusCallFailed, "a proxy mock"},
		{"metadata that is not base64", rule + `response:
    { headers: { x-raw-bin: "?" } }`, "", codes.Internal, StatusCallFailed,
			"header X-Raw-Bin: want base64"},
		{"metadata that is not ASCII", rule + `response:
    { headers: { x-city: Алматы } }`, "", codes.Internal, StatusCallFailed,
			"non-printable ASCII"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := ruleStore(t, tt.rules)
			method := tt.method
			if method == "" {
				method = getPrice
			}
			// the empty message is the same for every method
			empty := &healthpb.HealthCheckRequest{}
			err := startCalls(t, s).Invoke(t.Context(), method, empty, empty)
			text := strings.ReplaceAll(status.Convert(err).Message(), "\u00a0", " ")
			if status.Code(err) != tt.code ||
				!strings.HasPrefix(text, "stend: "+method+": ") ||
				!strings.Contains(text, tt.want) {
				t.Errorf("status = %v, want %v with %q", err, tt.code, tt.want)
			}
			if got := lastRecord(t, s).Response.Status; got != tt.status {
				t.Errorf("status in the history = %d, want %d", got, tt.status)
			}
			report, err := s.Verify(s.CurrentID())
			if err != nil || report.History.Verified {
				t.Errorf("report = %+v, %v, want an unverified history", report,
					err)
			}
			stubs, _ := s.Stubs(s.CurrentID())
			for _, st := range stubs {
				if st.Meta.Hits != 0 {
					t.Errorf("hits = %d, want the quota unused", st.Meta.Hits)
				}
			}
		})
	}
}

// grpc-go refuses a message over 4 MiB itself, before the mock sees the error.
func TestCall_TooLarge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := ruleStore(t, priceRules)
		l := bufconn.Listen(1 << 16)
		mockPort(t, New(s, grpctypes.FromDir("testdata")), l)
		_, err := invoke(t.Context(), t, dial(t, l),
			`{"sku": "`+strings.Repeat("a", 4<<20)+`"}`)
		if status.Code(err) != codes.ResourceExhausted {
			t.Errorf("status = %v, want RESOURCE_EXHAUSTED", err)
		}
		synctest.Wait() // for the record
		r := lastRecord(t, s).Response
		if m, _ := r.Body.(map[string]any); r.Status != StatusCallFailed ||
			!strings.Contains(fmt.Sprint(m["message"]), "larger than max") {
			t.Errorf("answer in the history = %+v, want %d with the reason", r,
				StatusCallFailed)
		}
	})
}

func TestCall_Record(t *testing.T) {
	s := ruleStore(t, priceRules)
	ctx := metadata.AppendToOutgoingContext(t.Context(), "x-user", "u1",
		"x-user", "u2", "x-trace-bin", "\x00\x01\xff")
	// protojson writes spaces by build, and an int64 is a string
	_, err := invoke(ctx, t, startCalls(t, s), `{"sku": "tea",
		"customerId": "9007199254740993"}`, grpc.UseCompressor(gzip.Name),
		grpc.CallAuthority("prices:8080"))
	if err != nil {
		t.Fatal(err)
	}
	r := lastRecord(t, s)
	const body = `{"sku":"tea","quantity":0,"customerId":"9007199254740993",` +
		`"lines":[]}`
	q := r.Request
	if q.Method != http.MethodPost || q.Path != getPrice ||
		q.Origin != "127.0.0.1" || q.BodyString != body {
		t.Errorf("request = %s %s %s %s, want POST %s from 127.0.0.1 with %s",
			q.Method, q.Path, q.Origin, q.BodyString, getPrice, body)
	}
	if m, ok := q.Body.(map[string]any); !ok || m["sku"] != "tea" {
		t.Errorf("body = %#v, want an object", q.Body)
	}
	for name, want := range map[string][]string{"Host": {"prices:8080"},
		"X-User": {"u1", "u2"}, "X-Trace-Bin": {"AAH/"}} {
		if got := q.Headers[name]; !slices.Equal(got, want) {
			t.Errorf("header %s = %v, want %v", name, got, want)
		}
	}
	if r.Hit.MockType != "static" || r.Hit.MockID == "" {
		t.Errorf("hit = %+v, want the stub", r.Hit)
	}
	if m, ok := r.Response.Body.(map[string]any); !ok ||
		m["priceCents"] != "45000" {
		t.Errorf("answer in the history = %#v, want the message", r.Response.Body)
	}
}

// A rule for one call wins over the general one, and a rule may ask for the
// name the client calls.
func TestCall_Choice(t *testing.T) {
	s := ruleStore(t, priceRules+`
- request:
    path: /prices.v1.Prices/Get
    headers: { Host: "gold:8080" }
  response: { body: '{"priceCents": "1"}' }
- request: { path: /prices.v1.Prices/Get }
  response: { headers: { grpc-status: UNAVAILABLE } }
  context: { times: 1 }
`)
	conn := startCalls(t, s)
	if _, err := invoke(t.Context(), t, conn, ""); status.Code(err) !=
		codes.Unavailable {
		t.Errorf("the first call = %v, want UNAVAILABLE", err)
	}
	for host, want := range map[string]string{"gold:8080": `"1"`,
		"prices:8080": `"45000"`} {
		got, err := invoke(t.Context(), t, conn, "", grpc.CallAuthority(host))
		if err != nil || !strings.Contains(got, `"priceCents":`+want) {
			t.Errorf("the price at %s = %s, %v, want %s", host, got, err, want)
		}
	}
}

// The type of the health service needs no descriptor set, and a call without
// one says where it is looked for.
func TestCall_NoSet(t *testing.T) {
	s := ruleStore(t, `
- request: { path: /grpc.health.v1.Health/Check }
  response: { body: '{"status": "SERVING"}' }
`)
	l := loopback(t)
	mockPort(t, New(s, grpctypes.FromDir("nowhere")), l)
	conn := dial(t, l)
	got, err := healthpb.NewHealthClient(conn).Check(t.Context(),
		&healthpb.HealthCheckRequest{})
	if err != nil || got.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Errorf("health = %v, %v, want SERVING", got, err)
	}
	_, err = invoke(t.Context(), t, conn, "")
	if err == nil || !strings.Contains(err.Error(), "nowhere/*.binpb") {
		t.Errorf("error = %v, want the directory of the sets", err)
	}
}

// A panic ends one call, not the process.
func TestCall_Panic(t *testing.T) {
	s := ruleStore(t, priceRules)
	find, broken := grpctypes.FromDir("testdata"), true
	l := loopback(t)
	mockPort(t, New(s, func(name string) (*protoregistry.Files,
		error) {
		if broken {
			broken = false
			panic("boom")
		}
		return find(name)
	}), l)
	conn := dial(t, l)
	if _, err := invoke(t.Context(), t, conn, ""); status.Code(err) !=
		codes.Internal {
		t.Errorf("the call = %v, want INTERNAL", err)
	}
	if _, err := invoke(t.Context(), t, conn, ""); err != nil {
		t.Errorf("the next call = %v, want an answer", err)
	}
}

func TestCall_DelayOverDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := ruleStore(t, `
- request: { path: /prices.v1.Prices/Get }
  response: { delay: 1h }
`)
		l := bufconn.Listen(1 << 16)
		mockPort(t, New(s, grpctypes.FromDir("testdata")), l)
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := invoke(ctx, t, dial(t, l), "")
		synctest.Wait() // for the record
		if d := time.Since(start); status.Code(err) != codes.DeadlineExceeded ||
			d != 300*time.Millisecond {
			t.Errorf("the call = %v after %v, want DEADLINE_EXCEEDED after "+
				"300ms", err, d)
		}
		if d := lastRecord(t, s).Hit.Delay; d != "1h0m0s" {
			t.Errorf("delay in the history = %q, want 1h0m0s", d)
		}
	})
}

// A call that is over at its deadline gets no answer of the mock, not even a
// client that has not noticed the deadline: this one does not watch it.
func TestCall_NoAnswerAtDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := bufconn.Listen(1 << 16)
		mockPort(t, New(ruleStore(t, `
- request: { path: /prices.v1.Prices/Get }
  response: { delay: 1h, body: '{"priceCents": "1"}' }
`), grpctypes.FromDir("testdata")), l)
		p := &http.Protocols{}
		p.SetUnencryptedHTTP2(true)
		transport := &http.Transport{Protocols: p,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return l.DialContext(ctx)
			}}
		defer transport.CloseIdleConnections()
		r, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
			"http://mock"+getPrice, strings.NewReader("\x00\x00\x00\x00\x00"))
		if err != nil {
			t.Fatal(err)
		}
		r.Header = http.Header{"Content-Type": {"application/grpc"}, "Te": {"trailers"},
			"Grpc-Timeout": {"300m"}}
		resp, err := transport.RoundTrip(r)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body) // the trailers come after it
		_ = resp.Body.Close()
		code := resp.Trailer.Get("Grpc-Status") + resp.Header.Get("Grpc-Status")
		if err != nil || len(body) > 0 || code != "4" {
			t.Errorf("got %q, grpc-status %q, %v; want no message and 4, DEADLINE_EXCEEDED",
				body, code, err)
		}
	})
}

// One port answers HTTP/1.1, HTTP/2 without TLS and gRPC.
func TestCall_OnePort(t *testing.T) {
	s := ruleStore(t, priceRules+`
- request: { path: /plain, method: GET }
  response: { status: 418, body: hello }
`)
	l := loopback(t)
	mockPort(t, New(s, grpctypes.FromDir("testdata")), l)
	if _, err := invoke(t.Context(), t, dial(t, l), ""); err != nil {
		t.Errorf("a gRPC call = %v, want an answer", err)
	}
	for _, major := range []int{1, 2} {
		p := &http.Protocols{}
		p.SetHTTP1(major == 1)
		p.SetUnencryptedHTTP2(major == 2)
		transport := &http.Transport{Protocols: p}
		defer transport.CloseIdleConnections()
		r, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
			"http://"+l.Addr().String()+"/plain", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := transport.RoundTrip(r)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || resp.ProtoMajor != major || resp.StatusCode != 418 ||
			string(body) != "hello" {
			t.Errorf("HTTP/%d = %s %s %q, %v, want 418 hello", major, resp.Proto,
				resp.Status, body, err)
		}
	}
}

// ReadHeaderTimeout does not end a connection between calls, and such a
// connection does not hold up a shutdown.
func TestCall_IdleConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := bufconn.Listen(1 << 16)
		srv := mockPort(t, New(ruleStore(t, priceRules),
			grpctypes.FromDir("testdata")), l)
		conn := dial(t, l)
		for range 2 {
			if _, err := invoke(t.Context(), t, conn, ""); err != nil {
				t.Fatal(err)
			}
			state := conn.GetState()
			time.Sleep(time.Minute)
			synctest.Wait()
			if got := conn.GetState(); got != state {
				t.Errorf("state after a minute = %v, want %v", got, state)
			}
		}
		start := time.Now()
		if err := srv.Shutdown(t.Context()); err != nil {
			t.Error(err)
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("shutdown took %v, want less than a second", d)
		}
	})
}
