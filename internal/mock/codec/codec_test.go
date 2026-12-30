package codec

import (
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func TestMarshalKeepsWireConventions(t *testing.T) {
	v := struct {
		Text  string         `json:"text"`
		List  []string       `json:"list"`
		Map   map[string]int `json:"map"`
		Order map[string]int `json:"order"`
	}{Text: "<a&b>", Order: map[string]int{"b": 2, "a": 1}}

	got, err := Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"text":"\u003ca\u0026b\u003e","list":null,"map":null,"order":{"a":1,"b":2}}`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestMarshalIndentedUsesFourSpaces(t *testing.T) {
	got, err := MarshalIndented(map[string]any{"a": []int{1}, "b": map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n    \"a\": [\n        1\n    ],\n    \"b\": {}\n}\n"
	if string(got) != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestParseAnyLastDuplicateWins(t *testing.T) {
	v, err := ParseAny([]byte(`{"a":{"x":1},"a":{"y":2}}`))
	if err != nil {
		t.Fatal(err)
	}
	obj := v.(map[string]any)
	a := obj["a"].(map[string]any)
	if _, merged := a["x"]; merged || a["y"] != 2.0 {
		t.Fatalf("duplicate object must replace, got %v", a)
	}
}

func TestParseAnyNumbers(t *testing.T) {
	for in, want := range map[string]any{
		"7":                      7.0,
		"1.5":                    1.5,
		"9007199254740992":       9007199254740992.0, // 1<<53
		"9007199254740993":       int64(9007199254740993),
		"-9007199254740993":      int64(-9007199254740993),
		"12345678901234567890":   uint64(12345678901234567890),
		"9007199254740993.0":     9007199254740992.0, // a fraction is a float64
		"1e3":                    1000.0,
		"1000000000000000000000": 1e21,
	} {
		if got, err := ParseAny([]byte(in)); err != nil || got != want {
			t.Errorf("%s = %T %v, %v; want %T %v", in, got, got, err, want, want)
		}
	}
}

func TestParseObject(t *testing.T) {
	for _, tc := range []struct {
		in      string
		wantErr bool
		wantNil bool
	}{
		{in: `{"a":1}`},
		{in: `null`, wantNil: true},
		{in: `[1]`, wantErr: true},
		{in: `"x"`, wantErr: true},
		{in: `{"a":1} x`, wantErr: true},
		{in: ``, wantErr: true},
		{in: `{"a":1e400}`, wantErr: true},
	} {
		obj, err := ParseObject([]byte(tc.in))
		if (err != nil) != tc.wantErr {
			t.Errorf("%q: err = %v, want error %v", tc.in, err, tc.wantErr)
		}
		if err == nil && (obj == nil) != tc.wantNil {
			t.Errorf("%q: nil map = %v, want %v", tc.in, obj == nil, tc.wantNil)
		}
	}
}

func TestDecodeFirst(t *testing.T) {
	var ids []string
	if err := DecodeFirst(strings.NewReader(`["a"] trailing`), &ids); err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != "a" {
		t.Fatalf("got %v", ids)
	}
	if err := DecodeFirst(strings.NewReader("  "), &ids); !errors.Is(err, io.EOF) {
		t.Fatalf("empty input: want io.EOF, got %v", err)
	}
	var s struct{ SrcHeader string }
	if err := DecodeFirst(strings.NewReader(`{"srcheader":"X"}`), &s); err != nil || s.SrcHeader != "X" {
		t.Fatalf("names must match ignoring case: %v %+v", err, s)
	}
}

func TestYAMLTwoSpace(t *testing.T) {
	out, err := YAMLTwoSpace([]map[string][]string{{"a": {"b"}}})
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "- a:\n    - b\n" {
		t.Fatalf("got %q", out)
	}
}

// TestYAMLRoundTrip: what the engine writes it also reads: a text that starts
// with a tab, a space or a line feed, and the key "<<", which is not a merge.
func TestYAMLRoundTrip(t *testing.T) {
	want := []any{
		"\tname\tprice\ntea\t450\n", "\n- item", " a\nb", "\n  query Q\n",
		"\u2028a\nb", "a\r\nb", "\xff\xfe",
		map[string]any{"<<": 1},
		map[string]any{"text": "\tHello,\nworld", "\ta\nb": "key"},
	}
	for _, encode := range []func(any) ([]byte, error){YAML, YAMLTwoSpace} {
		for _, v := range want {
			data, err := encode([]any{v})
			if err != nil {
				t.Fatal(err)
			}
			var got []any
			err = yaml.Unmarshal(data, &got)
			if err != nil || !reflect.DeepEqual(got, []any{v}) {
				t.Errorf("%q is read back as %q, %v, from %q", v, got, err, data)
			}
		}
	}
}
