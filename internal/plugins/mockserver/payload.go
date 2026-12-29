package mockserver

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/assanoff/stend/internal/mock"
	"github.com/assanoff/stend/internal/mock/codec"
)

// readStubs decodes the body of POST /mocks. Three payloads are accepted,
// tried in order:
//
//  1. mocks in the mock file format (JSON or YAML by Content-Type): a list,
//     or one mock as a JSON object, which means the same as in a list;
//  2. the flat JSON object the mock editor form posts (form_version=v2);
//  3. a short form with only request.method, request.path,
//     response.status, response.body and context.times: a JSON object with
//     these dotted names as keys, or form-encoded.
func readStubs(r *http.Request) ([]*mock.Stub, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, fail(http.StatusBadRequest, "read the payload: "+err.Error())
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, fail(http.StatusBadRequest, "empty payload")
	}
	ct := r.Header.Get("Content-Type")
	if isList(ct, body) {
		return stubList(ct, body)
	}
	st, err := editorStub(body)
	if errors.Is(err, errNotEditorForm) {
		st, err = singleStub(ct, body)
	}
	if _, ok := errors.AsType[*apiError](err); ok {
		return nil, err // it has its status
	}
	if err != nil {
		return nil, fail(http.StatusBadRequest, err.Error())
	}
	return []*mock.Stub{st}, nil
}

// isList reports whether a body, which is not blank, can only be a list of
// stubs: the editor form and the short form in JSON are one object.
func isList(ct string, body []byte) bool {
	ct = strings.ToLower(ct)
	first := bytes.TrimSpace(body)[0]
	if strings.Contains(ct, "application/json") {
		return first == '['
	}
	return (ct == "" || strings.Contains(ct, "yaml")) && first != '{'
}

// stubList decodes a list of stubs in the file format. What is wrong with a
// stub of it is the error.
func stubList(ct string, body []byte) ([]*mock.Stub, error) {
	var list []*mock.Stub
	if err := decodeAs(ct, bytes.NewReader(body), &list); err != nil {
		return nil, err
	}
	if strings.Contains(strings.ToLower(ct), "application/json") {
		// A second value after the list is refused.
		if _, err := codec.ParseAny(body); err != nil {
			return nil, fail(http.StatusBadRequest, err.Error())
		}
	}
	list = slices.DeleteFunc(list, func(st *mock.Stub) bool {
		return st == nil
	})
	if len(list) == 0 {
		return nil, fail(http.StatusBadRequest, errNoMock.Error())
	}
	return list, nil
}

// singleStub decodes a mock sent without a list. A JSON object is read as an
// element of the list is, and what is wrong with it is an error: the short
// form would drop the fields it does not know. An object with a key of the
// short form, and a body that is no object, are left to shortStub.
func singleStub(ct string, body []byte) (*mock.Stub, error) {
	obj, err := codec.ParseObject(body)
	if err != nil || len(obj) == 0 || hasShortField(obj) {
		return shortStub(ct, body)
	}
	var st mock.Stub
	if err := decodeAs(ct, bytes.NewReader(body), &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// errNoMock reports a payload that has no mock in it.
var errNoMock = errors.New("empty mock payload")

// errNotEditorForm reports that a body is not a mock editor payload.
var errNotEditorForm = errors.New("not a mock editor form")

// editorStub decodes the mock editor form. htmx (json-enc) posts it as a
// flat JSON object of strings keyed by dotted, indexed names:
//
//	{"form_version": "v2", "mode": "static",
//	 "request.method.value": "GET", "request.query_params[0].name": "page",
//	 "response.status": "200", "proxy.follow_redirect": "on"}
func editorStub(body []byte) (*mock.Stub, error) {
	var f map[string]string
	if codec.Unmarshal(bytes.TrimSpace(body), &f) != nil {
		return nil, errNotEditorForm
	}
	if strings.TrimSpace(f["form_version"]) != "v2" {
		return nil, errNotEditorForm
	}
	st, err := editorForm(f).stub()
	if err != nil {
		return nil, err
	}
	// The form takes what the source file would not load with, such as a wrong
	// regular expression or a negative delay.
	n, err := stubNode(st)
	if err != nil {
		return nil, err
	}
	return st, n.Decode(new(mock.Stub))
}

// editorForm is the flat field map of the mock editor.
type editorForm map[string]string

// field returns a trimmed field.
func (f editorForm) field(name string) string {
	return strings.TrimSpace(f[name])
}

// checked reads a checkbox: the browser sends "on" for a ticked box and
// nothing for a clear one.
func (f editorForm) checked(name string) bool {
	switch strings.ToLower(f.field(name)) {
	case "on", "true", "1", "yes":
		return true
	}
	return false
}

// number reads an integer field; empty or invalid gives 0.
func (f editorForm) number(name string) int {
	n, _ := strconv.Atoi(f.field(name))
	return n
}

// cond reads "<prefix>.matcher" and "<prefix>.value"; a blank value takes
// fallback and a blank matcher the default one.
func (f editorForm) cond(prefix, fallback string) mock.Cond {
	return mock.Cond{
		Op:  cmp.Or(mock.Op(f.field(prefix+".matcher")), mock.DefaultOp),
		Arg: cmp.Or(f.field(prefix+".value"), fallback),
	}
}

// rows returns the "<prefix>[i].<part>" fields of each table row, in
// index order, up to the first index with none of the parts present.
func (f editorForm) rows(prefix string, parts ...string) [][]string {
	var out [][]string
	for i := 0; ; i++ {
		row := make([]string, len(parts))
		present := false
		for j, part := range parts {
			v, ok := f[fmt.Sprintf("%s[%d].%s", prefix, i, part)]
			row[j] = v
			present = present || ok
		}
		if !present {
			return out
		}
		out = append(out, row)
	}
}

// condMap builds header or query conditions from the rows that have a name. A
// blank value is a value: ShouldBeEmpty does not read it, and "equal to an
// empty string" is a condition too.
func (f editorForm) condMap(prefix string) mock.CondMap {
	m := mock.CondMap{}
	for _, row := range f.rows(prefix, "name", "matcher", "value") {
		name := strings.TrimSpace(row[0])
		if name == "" {
			continue
		}
		m[name] = append(m[name], mock.Cond{
			Op:  cmp.Or(mock.Op(strings.TrimSpace(row[1])), mock.DefaultOp),
			Arg: strings.TrimSpace(row[2]),
		})
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

// headers builds response or proxy headers from the rows that have a name, a
// value a row. A value is not split at commas: a date has one.
func (f editorForm) headers(prefix string) mock.Headers {
	h := mock.Headers{}
	for _, row := range f.rows(prefix, "name", "value") {
		name := strings.TrimSpace(row[0])
		if name == "" {
			continue
		}
		h[name] = append(h[name], strings.TrimSpace(row[1]))
	}
	if len(h) == 0 {
		return nil
	}
	return h
}

// delay reads "<prefix>.delay.min" and "<prefix>.delay.max". A blank max is
// the min: a fixed delay, which the file format does not read without a max.
func (f editorForm) delay(prefix string) (mock.Delay, error) {
	lo, err := parseDuration(f.field(prefix + ".delay.min"))
	if err != nil {
		return mock.Delay{}, fmt.Errorf("invalid %s.delay.min: %w", prefix, err)
	}
	hi, err := parseDuration(f.field(prefix + ".delay.max"))
	if err != nil {
		return mock.Delay{}, fmt.Errorf("invalid %s.delay.max: %w", prefix, err)
	}
	hi = cmp.Or(hi, lo)
	if hi < lo {
		return mock.Delay{}, fmt.Errorf("%s.delay.max must be >= min", prefix)
	}
	return mock.Delay{Min: lo, Max: hi}, nil
}

func parseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	return time.ParseDuration(s)
}

// body reads the body condition. A valid matcher conditions the whole
// body; with an unknown one the pair is read as conditions on the JSON
// fields "matcher" and "value", the way the file format reads such an
// object. Without a value there is no condition, unless the matcher takes none.
func (f editorForm) body() (*mock.BodyCond, error) {
	c := f.cond("request.body", "")
	if c.Arg == "" && c.Op != "ShouldBeEmpty" && c.Op != "ShouldNotBeEmpty" {
		return nil, nil
	}
	data, err := codec.Marshal(c)
	if err != nil {
		return nil, err
	}
	var b mock.BodyCond
	if err := codec.Unmarshal(data, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

// stub builds the stub described by the form. The "mode" field picks the
// answer: static (the default), dynamic or proxy.
func (f editorForm) stub() (*mock.Stub, error) {
	st := &mock.Stub{
		Expect: mock.Expect{
			Method:  f.cond("request.method", http.MethodGet),
			Path:    f.cond("request.path", ""),
			Headers: f.condMap("request.headers"),
			Query:   f.condMap("request.query_params"),
		},
		Meta: &mock.Meta{Locked: f.checked("state.locked")},
	}
	if _, ok := f["context.times"]; ok {
		st.Quota = &mock.Quota{Times: max(f.number("context.times"), 0)}
	}
	if st.Expect.Path.Arg == "" {
		return nil, errors.New("request.path.value is required")
	}
	body, err := f.body()
	if err != nil {
		return nil, err
	}
	st.Expect.Body = body

	switch strings.ToLower(f.field("mode")) {
	case "dynamic":
		engine := mock.Engine(f.field("dynamic_response.engine"))
		if engine == "" {
			return nil, errors.New("dynamic_response.engine is required")
		}
		if !engine.Known() {
			return nil, fmt.Errorf("invalid dynamic engine %q", engine)
		}
		src := f.field("dynamic_response.script")
		if src == "" {
			return nil, errors.New("dynamic_response.script is required")
		}
		st.Script = &mock.Script{Engine: engine, Source: src}
	case "proxy":
		host := f.field("proxy.host")
		if host == "" {
			return nil, errors.New("proxy.host is required")
		}
		d, err := f.delay("proxy")
		if err != nil {
			return nil, err
		}
		st.Forward = &mock.Forward{
			Host:           host,
			Delay:          d,
			FollowRedirect: f.checked("proxy.follow_redirect"),
			SkipVerifyTLS:  f.checked("proxy.skip_verify_tls"),
			KeepHost:       f.checked("proxy.keep_host"),
			Headers:        f.headers("proxy.headers"),
		}
	default:
		d, err := f.delay("response")
		if err != nil {
			return nil, err
		}
		st.Reply = &mock.Reply{
			Status:  cmp.Or(f.number("response.status"), http.StatusOK),
			Body:    f["response.body"],
			Delay:   d,
			Headers: f.headers("response.headers"),
		}
	}
	return st, nil
}

// short holds the fields of the short form.
type short map[string]string

// shortFields are the keys the short form reads.
var shortFields = []string{
	"request.method", "request.path", "response.status", "response.body",
	"context.times",
}

// hasShortField reports whether a JSON object has a key of the short form,
// such as "request.path".
func hasShortField(obj map[string]any) bool {
	return slices.ContainsFunc(shortFields, func(name string) bool {
		_, ok := obj[name]
		return ok
	})
}

// shortStub decodes the short form: JSON (nested objects flatten to
// dotted keys) when the content type mentions json or is empty, otherwise
// form-encoded.
func shortStub(ct string, body []byte) (*mock.Stub, error) {
	s := short{}
	switch {
	case ct == "" || strings.Contains(strings.ToLower(ct), "json"):
		doc, err := codec.ParseAny(body)
		if err != nil {
			return nil, err
		}
		s.flatten("", doc)
	case mock.IsForm(ct):
		values, err := url.ParseQuery(string(body))
		if err != nil {
			return nil, err
		}
		for name, list := range values {
			s.set(name, list[0])
		}
	default:
		return nil, errors.New("unsupported payload format")
	}
	return s.stub()
}

// flatten collects the scalar members of a JSON document under dotted
// keys.
func (s short) flatten(prefix string, v any) {
	switch v := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			key := k
			if prefix != "" {
				key = prefix + "." + k
			}
			s.flatten(key, v[k])
		}
	case string:
		s.set(prefix, v)
	case float64:
		s.set(prefix, strconv.FormatFloat(v, 'f', -1, 64))
	case int64, uint64:
		s.set(prefix, fmt.Sprint(v))
	case bool:
		s.set(prefix, strconv.FormatBool(v))
	}
}

func (s short) set(key, value string) {
	if slices.Contains(shortFields, key) {
		s[key] = value
	}
}

// number reads an integer field; a blank one gives fallback.
func (s short) number(name string, fallback int) (int, error) {
	text := strings.TrimSpace(s[name])
	if text == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(text)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", name, err)
	}
	return n, nil
}

func (s short) stub() (*mock.Stub, error) {
	if !slices.ContainsFunc(shortFields, func(k string) bool {
		return strings.TrimSpace(s[k]) != ""
	}) {
		return nil, errNoMock
	}
	path := strings.TrimSpace(s["request.path"])
	if path == "" {
		return nil, errors.New("request.path is required")
	}
	method := cmp.Or(strings.ToUpper(strings.TrimSpace(s["request.method"])),
		http.MethodGet)
	status, err := s.number("response.status", http.StatusOK)
	if err != nil {
		return nil, err
	}
	times, err := s.number("context.times", 0)
	if err != nil {
		return nil, err
	}
	if times < 0 {
		return nil, errors.New("context.times must be >= 0")
	}
	return &mock.Stub{
		Expect: mock.Expect{Method: mock.Equal(method), Path: mock.Equal(path)},
		Reply:  &mock.Reply{Status: status, Body: s["response.body"]},
		Quota:  &mock.Quota{Times: times},
	}, nil
}
