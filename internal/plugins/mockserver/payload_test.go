package mockserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/mock"
)

func post(body, contentType string) ([]*mock.Stub, error) {
	r := httptest.NewRequest("POST", "/api/mockserver/api/mocks", strings.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	return readStubs(r)
}

func TestReadStubsFileFormat(t *testing.T) {
	stubs, err := post(`[{"request":{"method":"GET","path":"/a","headers":{"X":"1"}},
		"response":{"status":201}}]`, "application/json")
	if err != nil || len(stubs) != 1 ||
		!slices.Equal(stubs[0].Expect.Headers["X"], []mock.Cond{mock.Equal("1")}) {
		t.Fatalf("got %+v %v", stubs, err)
	}
	stubs, err = post("- request:\n    path: /y\n  response:\n    status: 200\n", "")
	if err != nil || len(stubs) != 1 || stubs[0].Expect.Path.Arg != "/y" {
		t.Fatalf("YAML without a content type: %+v %v", stubs, err)
	}
}

// TestOneYAMLDocument: mocks after a --- were dropped with a 200. An empty
// document at the end holds none.
func TestOneYAMLDocument(t *testing.T) {
	const one = "- request: { path: /one }\n  response: { status: 200 }\n"
	const two = "- request: { path: /two }\n  response: { status: 200 }\n"
	path := writeTemp(t, one)
	p, h := newTestPlugin(t, path)
	p.loadInitialMocks()
	id := onlyStub(t, p).Meta.ID
	const api = "/api/mockserver/api/mocks"
	for _, tc := range []struct {
		method, target, body string
		status               int
	}{
		{"POST", api, one + "---\n" + two, 400},
		{"POST", api, one + "---\n---\n" + two, 400},
		{"POST", api, one + "---\n[", 400},
		{"PUT", api + "/" + id, one[2:] + "---\n" + two[2:], 400},
		{"PUT", api + "/" + id, "---\n" + strings.ReplaceAll(one[2:], "\n  ", "\n") +
			"---\n# the end\n", 200},
		{"POST", api + "?reset=true", "---\n" + one + "---\n", 200},
	} {
		w := do(h, tc.method, tc.target, "application/x-yaml", tc.body)
		if w.Code != tc.status {
			t.Errorf("%s %q: %d %s, want %d", tc.method, tc.body, w.Code, w.Body, tc.status)
		}
		onlyStub(t, p) // a refused request adds nothing
	}

	// at the start of a stand
	p, _ = newTestPlugin(t, writeTemp(t, one+"---\n"+two))
	status := p.loadInitialMocks()
	if n := len(p.store.Current().Mocks); status.Success || n != 0 ||
		!strings.Contains(status.Message, "more than one YAML document") {
		t.Errorf("start: %+v with %d mocks, want none and the reason", status, n)
	}
}

// A single JSON object keeps every field: it is read as the element of a list
// is, method and path included.
func TestReadStubsSingleObject(t *testing.T) {
	stubs, err := post(`{"request":{"method":"post","path":" /one ","headers":{"X":"y"}},
		"response":{"status":201,"body":"b"},"context":{"times":2}}`, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	st := stubs[0]
	if st.Expect.Method != mock.Equal("post") || st.Expect.Path != mock.Equal(" /one ") ||
		!reflect.DeepEqual(st.Expect.Headers, mock.CondMap{"X": {mock.Equal("y")}}) ||
		st.Reply.Status != 201 || st.Reply.Body != "b" || st.Quota.Times != 2 {
		t.Fatalf("got %+v %+v %+v", st.Expect, st.Reply, st.Quota)
	}
}

func TestReadStubsSingleObjectMeansItsList(t *testing.T) {
	const js = "application/json"
	for name, tc := range map[string]struct{ ct, body string }{
		"every matcher and the whole reply": {js, `{"request":{"method":"POST","path":"/a",
			"headers":{"X-Token":{"matcher":"ShouldMatch","value":"^t"}},
			"query_params":{"page":"1"},"body":{"sku":"tea"}},
			"response":{"status":201,"headers":{"X-Reply":"r"},"body":"x","delay":50000000}}`},
		"no method":  {js, `{"request":{"path":"/a"},"response":{"status":200}}`},
		"no request": {js, `{"response":{"status":200}}`},
		"dynamic_response": {js, `{"request":{"path":"/d"},
			"dynamic_response":{"engine":"lua","script":"return {}"}}`},
		"proxy":           {js, `{"request":{"path":"/p"},"proxy":{"host":"http://up","keep_host":true}}`},
		"locked":          {js, `{"request":{"path":"/l"},"response":{},"state":{"locked":true}}`},
		"no content type": {"", `{"request":{"path":"/y"},"response":{"delay":"50ms"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := post(tc.body, tc.ct)
			if err != nil {
				t.Fatal(err)
			}
			want, err := post("["+tc.body+"]", tc.ct)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v, want %+v as in a list", *got[0], *want[0])
			}
		})
	}
}

// What the file format refuses is an error: the short form would take the
// object without the field that is wrong.
func TestReadStubsBadSingleObject(t *testing.T) {
	const js = "application/json"
	for name, tc := range map[string]struct{ ct, body, want string }{
		"unknown matcher": {js, `{"request":{"path":{"matcher":"Nope","value":"/a"}},
			"response":{"status":200}}`, `invalid matcher "Nope"`},
		"status as text": {js, `{"request":{"path":"/a"},"response":{"status":"201"}}`,
			"/response/status"},
		"two objects": {js, `{"request":{"path":"/a"}} {"request":{"path":"/b"}}`,
			"after top-level value"},
		"form content type": {"application/x-www-form-urlencoded",
			`{"request":{"path":"/a"},"response":{"status":200}}`, "unsupported media type"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := post(tc.body, tc.ct)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}

// A second JSON value after the list is an error, as after an object: its mocks
// would be lost without a word.
func TestReadStubsTwoLists(t *testing.T) {
	const list = `[{"request":{"path":"/a"},"response":{"status":200}}]`
	if stubs, err := post(list+"\n", "application/json"); err != nil || len(stubs) != 1 {
		t.Fatalf("one list: %+v %v", stubs, err)
	}
	for _, ct := range []string{"application/json", "Application/JSON; charset=utf-8"} {
		stubs, err := post(list+"\n"+list, ct)
		if err == nil || !strings.Contains(err.Error(), "after top-level value") {
			t.Errorf("content type %q: got %d stubs and %v, want an error", ct,
				len(stubs), err)
		}
	}
}

// What is wrong with a mock of a list is the error, with its place: not that the
// list is no short form either.
func TestReadStubsBadList(t *testing.T) {
	const js, yml = "application/json", "application/x-yaml"
	const badStatus = "- request: {path: /a}\n  response:\n    status: abc\n"
	const badRegexp = "- request: {path: {matcher: ShouldMatch, value: '/a['}}\n" +
		"  response: {status: 200}\n"
	for name, tc := range map[string]struct{ ct, body, want string }{
		"yaml status":     {yml, badStatus, "line 3"},
		"no content type": {"", badStatus, "line 3"},
		"yaml syntax":     {yml, "- request: {path: /a\n", "line 1"},
		"yaml regexp":     {yml, badRegexp, "missing closing ]"},
		"yaml comment":    {yml, "# no mocks yet\n", "empty payload"},
		"yaml empty list": {yml, "[]", "empty mock payload"},
		"json status": {js, `[{"request":{"path":"/a"},"response":{"status":"abc"}}]`,
			"/0/response/status"},
		"json regexp": {js, `[{"request":{"path":{"matcher":"ShouldMatch","value":"/a["}},
			"response":{"status":200}}]`, "missing closing ]"},
		"json syntax": {js, `[{"request":{"path":"/a"}`, "unexpected EOF"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := post(tc.body, tc.ct)
			if e, ok := errors.AsType[*apiError](err); !ok || e.status != http.StatusBadRequest ||
				!strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want a 400 with %q", err, tc.want)
			}
		})
	}
}

func TestReadStubsShortForm(t *testing.T) {
	stubs, err := post("request.path=/f&response.status=202&context.times=1",
		"application/x-www-form-urlencoded")
	if err != nil || stubs[0].Expect.Method != mock.Equal("GET") || stubs[0].Reply.Status != 202 {
		t.Fatalf("got %+v %v", stubs, err)
	}
	stubs, err = post(`{"request.path":"/x","request.method":"post","response":{"status":201}}`,
		"application/json")
	if err != nil || stubs[0].Expect.Method != mock.Equal("POST") ||
		stubs[0].Expect.Path != mock.Equal("/x") || stubs[0].Reply.Status != 201 {
		t.Fatalf("dotted keys: got %+v %v", stubs, err)
	}
	for body, ct := range map[string]string{
		`{"response.status":200}`:                       "application/json",
		`{"request.path":"/x","response.status":200.9}`: "application/json",
		`{"request.path":"/x","context.times":-1}`:      "application/json",
		`[]`:              "application/json",
		"- request: {}\n": "text/plain",
		"   ":             "application/json",
	} {
		if _, err := post(body, ct); err == nil {
			t.Errorf("%q (%s): want an error", body, ct)
		}
	}
}

// A number of the short form is the text of the answer, all of it.
func TestReadStubsShortFormNumbers(t *testing.T) {
	for number, want := range map[string]string{
		"1.5":              "1.5",
		"7":                "7",
		"1e20":             "100000000000000000000",
		"9007199254740993": "9007199254740993",
	} {
		stubs, err := post(`{"request.path":"/x","response.body":`+number+`}`, "application/json")
		if err != nil || stubs[0].Reply.Body != want {
			t.Errorf("%s: got %+v %v, want the body %s", number, stubs, err, want)
		}
	}
}

func TestReadStubsContentType(t *testing.T) {
	const form = "request.path=/f"
	for _, ct := range []string{"Application/X-WWW-Form-Urlencoded",
		"application/x-www-form-urlencoded; charset=utf-8"} {
		if stubs, err := post(form, ct); err != nil || len(stubs) != 1 {
			t.Errorf("a form as %q: got %d stubs and %v", ct, len(stubs), err)
		}
	}
	_, err := post(`{"request":{"path":"/a"},"response":{"status":200}}`, "text/plain")
	if e, ok := errors.AsType[*apiError](err); !ok || e.status != http.StatusUnsupportedMediaType {
		t.Errorf("a mock as text/plain: got %v, want a 415", err)
	}
}

func editorPost(t *testing.T, fields map[string]string) (*mock.Stub, error) {
	t.Helper()
	data, _ := json.Marshal(fields)
	stubs, err := post(string(data), "application/json")
	if err != nil {
		return nil, err
	}
	return stubs[0], nil
}

func TestEditorFormStatic(t *testing.T) {
	st, err := editorPost(t, map[string]string{
		"form_version": "v2", "mode": "static",
		"request.method.value": "", "request.path.matcher": "ShouldStartWith",
		"request.path.value": " /orders ", "request.body.matcher": "ShouldContainSubstring",
		"request.body.value":           "needle",
		"request.query_params[0].name": "page", "request.query_params[0].value": "1",
		"request.query_params[1].name": "", "request.query_params[1].value": "",
		"request.headers[0].name": "X-Token", "request.headers[0].matcher": "ShouldMatch",
		"request.headers[0].value": "^t",
		"response.status":          "", "response.body": "  raw  ",
		"response.headers[0].name": "Expires", "response.headers[0].value": " Wed, 21 Oct ",
		"response.headers[1].name": "X-Two", "response.headers[1].value": "a",
		"response.headers[2].name": "X-Two", "response.headers[2].value": "",
		"response.delay.min": "10ms", "context.times": "-3", "state.locked": "on",
	})
	if err != nil {
		t.Fatal(err)
	}
	if st.Expect.Method != mock.Equal("GET") ||
		st.Expect.Path != (mock.Cond{Op: "ShouldStartWith", Arg: "/orders"}) ||
		st.Expect.Body.Whole.Arg != "needle" || len(st.Expect.Query) != 1 ||
		!slices.Equal(st.Expect.Headers["X-Token"], []mock.Cond{{Op: "ShouldMatch", Arg: "^t"}}) {
		t.Fatalf("request: %+v", st.Expect)
	}
	headers := mock.Headers{"Expires": {"Wed, 21 Oct"}, "X-Two": {"a", ""}}
	if st.Reply.Status != 200 || st.Reply.Body != "  raw  " ||
		!reflect.DeepEqual(st.Reply.Headers, headers) ||
		st.Reply.Delay != (mock.Delay{Min: 10 * time.Millisecond, Max: 10 * time.Millisecond}) {
		t.Fatalf("reply: %+v", st.Reply)
	}
	if st.Quota.Times != 0 || !st.Meta.Locked {
		t.Fatalf("state: %+v %+v", st.Quota, st.Meta)
	}
}

func TestEditorFormModes(t *testing.T) {
	st, err := editorPost(t, map[string]string{
		"form_version": "v2", "mode": "proxy", "request.path.value": "/p",
		"proxy.host": " http://up ", "proxy.follow_redirect": "on", "proxy.keep_host": "yes",
		"proxy.delay.min": "1ms", "proxy.delay.max": "2ms",
		"proxy.headers[0].name": "Authorization", "proxy.headers[0].value": "Bearer t",
	})
	if err != nil || st.Forward.Host != "http://up" || !st.Forward.FollowRedirect ||
		st.Forward.SkipVerifyTLS || !st.Forward.KeepHost || st.Reply != nil {
		t.Fatalf("proxy: %+v %v", st, err)
	}
	st, err = editorPost(t, map[string]string{
		"form_version": "v2", "mode": "Dynamic", "request.path.value": "/d",
		"request.body.matcher": "Unknown", "request.body.value": "x",
		"dynamic_response.engine": "lua", "dynamic_response.script": "  return {}  ",
	})
	if err != nil || st.Script.Source != "return {}" || st.Expect.Body.Fields["matcher"] != mock.Equal("Unknown") {
		t.Fatalf("dynamic: %+v %v", st, err)
	}
	for name, fields := range map[string]map[string]string{
		"no path":    {"form_version": "v2"},
		"bad engine": {"form_version": "v2", "mode": "dynamic", "request.path.value": "/d", "dynamic_response.engine": "perl", "dynamic_response.script": "x"},
		"no script":  {"form_version": "v2", "mode": "dynamic", "request.path.value": "/d", "dynamic_response.engine": "lua"},
		"no host":    {"form_version": "v2", "mode": "proxy", "request.path.value": "/d"},
		"bad delay":  {"form_version": "v2", "request.path.value": "/d", "response.delay.min": "5ms", "response.delay.max": "1ms"},
	} {
		if _, err := editorPost(t, fields); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := editorStub([]byte(`{"form_version":"v1"}`)); !errors.Is(err, errNotEditorForm) {
		t.Fatalf("got %v", err)
	}
}
