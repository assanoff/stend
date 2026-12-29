package script

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/assanoff/stend/internal/mock"
	"github.com/assanoff/stend/internal/mock/codec"
)

func request(body string) *mock.Incoming {
	req := &mock.Incoming{
		Path:        "/orders/7",
		Method:      "POST",
		BodyString:  body,
		Body:        body,
		QueryParams: url.Values{"limit": {"3"}},
		Headers:     http.Header{"Authorization": {"Bearer at.42"}},
	}
	if obj, err := codec.ParseObject([]byte(body)); err == nil {
		req.Body = obj
	}
	return req
}

func render(t *testing.T, engine mock.Engine, src string, req *mock.Incoming) *mock.Reply {
	t.Helper()
	r, err := Render(t.Context(), &mock.Script{Engine: engine, Source: src}, req)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	return r
}

func TestYAMLTemplate(t *testing.T) {
	src := `status: 201
headers:
  X-Path: {{ .Request.Path }}
  X-List: [a, b]
delay: 5ms
body: '{{ .Request.Headers.Get "Authorization" | trimPrefix "Bearer " }} {{ seq }}{{ seq }}'
`
	r := render(t, mock.EngineGoTemplate, src, request(""))
	if r.Status != 201 || r.Body != "at.42 12" || r.Delay.Min != 5*time.Millisecond {
		t.Fatalf("got %+v", r)
	}
	if strings.Join(r.Headers["X-List"], ",") != "a,b" ||
		strings.Join(r.Headers["X-Path"], ",") != "/orders/7" {
		t.Fatalf("got %+v", r.Headers)
	}
}

// TestNotAReply: what does not decode as a reply is an error, never an answer
// without the part that is wrong.
func TestNotAReply(t *testing.T) {
	const body = `{"order":{"id":1}}`
	for _, tt := range []struct {
		name   string
		engine mock.Engine
		src    string
		want   string // the error has it
	}{
		{"yaml status", mock.EngineGoTemplateYAML, "body: partial\nstatus: nope\n", "nope"},
		{"yaml quotes of the request", mock.EngineGoTemplateYAML,
			"status: 503\nbody: \"{{ .Request.BodyString }}\"", "yaml:"},
		{"yaml apostrophe", mock.EngineGoTemplateYAML, "status: 503\nbody: 'it's broken'", "yaml:"},
		{"json status as text", mock.EngineGoTemplateJSON, `{"status":"503"}`,
			`status: "503" is not a whole number`},
		{"json fractional status", mock.EngineGoTemplateJSON, `{"status":201.5}`,
			"201.5 is not a whole number"},
		{"json delay", mock.EngineGoTemplateJSON, `{"delay":"5ms"}`, `delay: "5ms" is not`},
		{"json delay bound", mock.EngineGoTemplateJSON, `{"delay":{"min":1,"max":"2"}}`,
			`delay: max: "2" is not`},
		{"json header", mock.EngineGoTemplateJSON, `{"headers":{"A":"a","B":5}}`,
			"headers: B: 5 is not a string"},
		{"json headers", mock.EngineGoTemplateJSON, `{"headers":["A"]}`, "is not an object"},
		{"lua list with a hole", mock.EngineLua, `return {body = {1, 2, nil, 4}}`, "sparse array"},
		{"lua mixed keys", mock.EngineLua, `return {body = {1, a = 2}}`, "mixed or invalid key"},
		{"lua function", mock.EngineLua, `return {body = {f = function() end}}`, "cannot encode function"},
		{"lua table in itself", mock.EngineLua, `local t = {}
t.t = t
return {body = t}`, "a table that has itself inside"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, err := Render(t.Context(), &mock.Script{Engine: tt.engine, Source: tt.src}, request(body))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %+v, %v; want an error with %q", r, err, tt.want)
			}
		})
	}
}

// TestLuaBody: a script answers with a part of the request, and with one table
// in two places.
func TestLuaBody(t *testing.T) {
	const body = `{"order":{"id":9007199254740993,"lines":[1,"a",null]}}`
	for src, want := range map[string]string{
		`return {body = {got = request.body.order}}`:        `{"got":{"id":9007199254740993,"lines":[1,"a",null]}}`,
		`return {body = request.body.order.lines}`:          `[1,"a",null]`,
		`return {body = request.body}`:                      body,
		`local t = {a = 1}; return {body = {x = t, y = t}}`: `{"x":{"a":1},"y":{"a":1}}`,
		`return {body = {}}`:                                `[]`,
	} {
		if r := render(t, mock.EngineLua, src, request(body)); r.Body != want {
			t.Errorf("%s: got %s, want %s", src, r.Body, want)
		}
	}
}

func TestJSONTemplate(t *testing.T) {
	for _, tc := range []struct {
		name, out string
		want      mock.Reply
	}{
		{"object body", `{"status":201,"body":{"b":1,"a":"<&>"}}`,
			mock.Reply{Status: 201, Body: `{"a":"\u003c\u0026\u003e","b":1}`}},
		{"string body", `{"status":200,"body":"text"}`, mock.Reply{Status: 200, Body: "text"}},
		{"no body", `{"status":204}`, mock.Reply{Status: 204, Body: "null"}},
		{"null document", `null`, mock.Reply{Body: "null"}},
		{"null is a field left out", `{"status":null,"delay":null,"headers":null,"body":"x"}`,
			mock.Reply{Body: "x"}},
		{"inverted delay is kept", `{"delay":{"min":5,"max":1}}`,
			mock.Reply{Body: "null", Delay: mock.Delay{Min: 5, Max: 1}}},
		{"names ignore case", `{"Status":209,"status":210,"BODY":"upper"}`,
			mock.Reply{Status: 210, Body: "null"}},
		{"delay object", `{"delay":{"min":1000,"max":2000},"headers":{"X":["1",null]}}`,
			mock.Reply{Body: "null", Delay: mock.Delay{Min: 1000, Max: 2000},
				Headers: mock.Headers{"X": {"1", ""}}}},
	} {
		got := render(t, mock.EngineGoTemplateJSON, tc.out, request(""))
		if !sameReply(*got, tc.want) {
			t.Errorf("%s: got %+v, want %+v", tc.name, *got, tc.want)
		}
	}

	if _, err := Render(t.Context(), &mock.Script{Engine: mock.EngineGoTemplateJSON, Source: "[1]"},
		request("")); err == nil {
		t.Fatal("a non-object document is an error")
	}
	if _, err := Render(t.Context(), &mock.Script{Engine: mock.EngineGoTemplateJSON, Source: "{{ if }"},
		request("")); err == nil || !strings.Contains(err.Error(), "template: engine:") {
		t.Fatalf("parse errors name the template: %v", err)
	}
}

func sameReply(a, b mock.Reply) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func TestHelpersSeqIsPerRender(t *testing.T) {
	src := `{"status": 200, "body": {"ids": [{{ seq }}, {{ seq }}, {{ seqReset 10 }}{{ seq }}],
	"pick": "{{ fakePick "only" }}", "n": {{ fakeNumber 5 5 }}, "d": "{{ fakeDigits 4 }}"}}`
	for range 2 {
		r := render(t, mock.EngineGoTemplateJSON, src, request(""))
		var out struct {
			IDs  []int  `json:"ids"`
			Pick string `json:"pick"`
			N    int    `json:"n"`
			D    string `json:"d"`
		}
		if err := json.Unmarshal([]byte(r.Body), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.IDs) != 3 || out.IDs[0] != 1 || out.IDs[1] != 2 || out.IDs[2] != 10 ||
			out.Pick != "only" || out.N != 5 || len(out.D) != 4 {
			t.Fatalf("got %+v", out)
		}
	}
}

// fakeUUID and Sprig's uuidv4 render a new random version 4 UUID in the
// canonical form.
func TestHelpersUUID(t *testing.T) {
	r := render(t, mock.EngineGoTemplate, `body: '{{ fakeUUID }} {{ uuidv4 }}'`, request(""))
	a, b, _ := strings.Cut(r.Body, " ")
	for _, s := range []string{a, b} {
		id, err := uuid.Parse(s)
		if err != nil || id.String() != s || id[6]>>4 != 4 {
			t.Errorf("got %q, want a canonical version 4 UUID", s)
		}
	}
	if a == b {
		t.Errorf("UUID repeated %q", a)
	}
}

func TestLua(t *testing.T) {
	src := `
local v = request.body.variant
if v == "table" then
  return {status = 201, headers = {["content-type"] = "application/json", x_two = {"a", "b"}},
          body = {path = request.path, q = request.query_params.limit[1], list = {1, 2}}}
elseif v == "delay" then
  return {status = "0x10", body = 1.5, delay = {min = "5ms", max = "7ms"}}
elseif v == "plain-delay" then
  return {status = true, delay = "5ms"}
elseif v == "array" then
  return {200}
elseif v == "nothing" then
  return
end
error("boom")`

	r := render(t, mock.EngineLua, src, request(`{"variant":"table"}`))
	if r.Status != 201 || r.Body != `{"list":[1,2],"path":"/orders/7","q":"3"}` {
		t.Fatalf("got %+v", r)
	}
	if strings.Join(r.Headers["Content-type"], ",") != "application/json" ||
		strings.Join(r.Headers["XTwo"], ",") != "a,b" {
		t.Fatalf("header names are matched in their Lua spelling: %+v", r.Headers)
	}

	r = render(t, mock.EngineLua, src, request(`{"variant":"delay"}`))
	if r.Status != 16 || r.Body != "1.5" || r.Delay.Min != 5*time.Millisecond ||
		r.Delay.Max != 7*time.Millisecond {
		t.Fatalf("got %+v", r)
	}
	r = render(t, mock.EngineLua, src, request(`{"variant":"plain-delay"}`))
	if r.Status != 1 || r.Delay.Min != 0 {
		t.Fatalf("a plain delay has no effect: %+v", r)
	}
	for _, v := range []string{"array", "nothing", "boom"} {
		if _, err := Render(t.Context(), &mock.Script{Engine: mock.EngineLua, Source: src},
			request(`{"variant":"`+v+`"}`)); err == nil {
			t.Errorf("%s: want an error", v)
		}
	}
	if _, err := Render(t.Context(), &mock.Script{Engine: mock.EngineLua, Source: `return os.time()`},
		request("")); err == nil {
		t.Fatal("os is not available")
	}
}
