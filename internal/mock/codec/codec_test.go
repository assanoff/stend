package codec

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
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

func TestWriteIndentedUsesFourSpaces(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteIndented(&buf, map[string]any{"a": []int{1}, "b": map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	want := "{\n    \"a\": [\n        1\n    ],\n    \"b\": {}\n}\n"
	if buf.String() != want {
		t.Fatalf("got %q, want %q", buf.String(), want)
	}
}

func TestParseAnyLastDuplicateWins(t *testing.T) {
	v, err := ParseAny([]byte(`{"a":{"x":1},"a":{"y":2},"n":12345678901234567890}`))
	if err != nil {
		t.Fatal(err)
	}
	obj := v.(map[string]any)
	a := obj["a"].(map[string]any)
	if _, merged := a["x"]; merged || a["y"] != 2.0 {
		t.Fatalf("duplicate object must replace, got %v", a)
	}
	if obj["n"] != 12345678901234567890.0 {
		t.Fatalf("numbers decode as float64, got %T", obj["n"])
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
