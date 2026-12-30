package mock

import (
	"net/http"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/assanoff/stend/internal/mock/codec"
)

func TestLookup(t *testing.T) {
	doc, err := codec.ParseObject([]byte(`{
		"user_ids": ["50001", "50002"],
		"order": {"items": [{"id": 7}, {"id": 8}]},
		"grid": [[1, 2], [3, 4]],
		"meta": {"a.b": "dotted"},
		"a.b": {"c": "prefix with dot"},
		"text": "plain"
	}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		sel  string
		want string
	}{
		{"user_ids[0]", "50001"},
		{"user_ids[1]", "50002"},
		{"user_ids[5]", ""},
		{"order.items[1].id", "8"},
		{"grid[1][0]", "3"},
		{"meta[a.b]", "dotted"},
		{"a.b[c]", "prefix with dot"},
		{"text[0]", "plain"},
		{"missing.deeper", ""},
		{"order.items", `[]interface {}{map[string]interface {}{"id":7}, map[string]interface {}{"id":8}}`},
	} {
		if got := textOf(lookup(doc, tc.sel)); got != tc.want {
			t.Errorf("lookup(%q) = %q, want %q", tc.sel, got, tc.want)
		}
	}
}

func TestTextOf(t *testing.T) {
	for v, want := range map[any]string{
		nil: "", true: "true", 1.5: "1.5", 1e21: "1000000000000000000000", "s": "s",
		int64(-9007199254740993): "-9007199254740993",
		uint64(1 << 63):          "9223372036854775808",
	} {
		if got := textOf(v); got != want {
			t.Errorf("textOf(%v) = %q, want %q", v, got, want)
		}
	}
}

func TestBodyCondFields(t *testing.T) {
	var b BodyCond
	err := yaml.Unmarshal([]byte("user_ids[0]: {matcher: ShouldEqual, value: \"1\"}\nscope[0]: read\n"), &b)
	if err != nil || b.Whole != nil || len(b.Fields) != 2 {
		t.Fatalf("got %+v %v", b, err)
	}
	jsonHeaders := http.Header{"Content-Type": {"application/json"}}
	if !b.test(jsonHeaders, `{"user_ids":["1"],"scope":["read"]}`) {
		t.Fatal("JSON body should match")
	}
	if b.test(jsonHeaders, `[1]`) {
		t.Fatal("a JSON array never matches field conditions")
	}
	for ct, want := range map[string]bool{
		"application/x-www-form-urlencoded":                true,
		"application/x-www-form-urlencoded; charset=UTF-8": true,
		"application/x-www-form-urlencoded; charset":       true,
		"Application/X-WWW-Form-Urlencoded":                true,
		"text/plain":                                       false,
		"":                                                 false,
	} {
		form := http.Header{"Content-Type": {ct}}
		if got := b.test(form, "user_ids=1&scope=read&scope=write"); got != want {
			t.Errorf("form body as %q: match = %v, want %v", ct, got, want)
		}
	}

	empty := BodyCond{Fields: map[string]Cond{"absent": {Op: "ShouldBeEmpty"}}}
	if !empty.test(nil, `null`) {
		t.Fatal("a missing field compares as empty text")
	}
}

func TestBodyCondDecoding(t *testing.T) {
	var whole, fields, fallback BodyCond
	if err := codec.Unmarshal([]byte(`"exact"`), &whole); err != nil || whole.Whole == nil {
		t.Fatalf("string body is a whole condition: %+v %v", whole, err)
	}
	if err := codec.Unmarshal([]byte(`{"code":"000000"}`), &fields); err != nil ||
		fields.Fields["code"] != Equal("000000") {
		t.Fatalf("object body is field conditions: %+v %v", fields, err)
	}
	// An object naming an unknown matcher reads as two field conditions.
	err := codec.Unmarshal([]byte(`{"matcher":"ShouldFoo","value":"x"}`), &fallback)
	if err != nil || fallback.Fields["matcher"] != Equal("ShouldFoo") {
		t.Fatalf("got %+v %v", fallback, err)
	}
	out, err := codec.Marshal(Expect{Body: &whole})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"path":{"matcher":"","value":""},"method":{"matcher":"","value":""},` +
		`"body":{"matcher":"ShouldEqual","value":"exact"}}`
	if string(out) != want {
		t.Fatalf("got %s", out)
	}
}
