package mock

import (
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/assanoff/stend/internal/mock/codec"
)

func TestOperators(t *testing.T) {
	for _, tc := range []struct {
		op        Op
		got, want string
		ok        bool
	}{
		{"ShouldEqual", "a", "a", true},
		{"ShouldEqual", "a", "b", false},
		{"ShouldNotEqual", "a", "b", true},
		{"ShouldResemble", "a", "a", true},
		{"ShouldNotResemble", "a", "a", false},
		{"ShouldMatch", "/v1/orders/42", `^/v1/orders/\d+$`, true},
		{"ShouldMatch", "x", "(", false},
		{"ShouldNotMatch", "x", "y", true},
		{"ShouldNotMatch", "x", "(", true},
		{"ShouldContainSubstring", "abc", "b", true},
		{"ShouldNotContainSubstring", "abc", "b", false},
		{"ShouldStartWith", "abc", "", true},
		{"ShouldNotStartWith", "abc", "", false},
		{"ShouldEndWith", "abc", "bc", true},
		{"ShouldNotEndWith", "abc", "x", true},
		{"ShouldBeEmpty", "", "ignored", true},
		{"ShouldNotBeEmpty", "", "", false},
		{"ShouldAlmostEqual", "1", "1", false},
		{"ShouldNotAlmostEqual", "1", "2", false},
		{"ShouldEqualJSON", `{"b":[1,2.0],"a":null}`, `{"a":null,"b":[1,2]}`, true},
		{"ShouldEqualJSON", `{"a":1}`, `{"a":"1"}`, false},
		{"ShouldEqualJSON", `{"id":9007199254740992}`, `{"id":9007199254740993}`, false},
		{"ShouldEqualJSON", `{"id":9007199254740993}`, `{"id": 9007199254740993}`, true},
		{"ShouldEqualJSON", `[1e17]`, `[100000000000000000]`, true},
		{"ShouldEqualJSON", ``, ``, false},
		{"ShouldUnknown", "a", "a", false},
	} {
		if got := (Cond{Op: tc.op, Arg: tc.want}).test(tc.got); got != tc.ok {
			t.Errorf("%s(%q, %q) = %v, want %v", tc.op, tc.got, tc.want, got, tc.ok)
		}
	}
}

func TestOpsOrderStartsWithDefault(t *testing.T) {
	ops := Ops()
	if len(ops) != 17 || ops[0] != DefaultOp || ops[len(ops)-1] != "ShouldEqualJSON" {
		t.Fatalf("unexpected operator list %v", ops)
	}
}

func TestCondDecoding(t *testing.T) {
	for _, tc := range []struct {
		name, json, yaml string
		want             Cond
		wantErr          bool
	}{
		{name: "scalar", json: `"GET"`, yaml: `GET`, want: Equal("GET")},
		{name: "object", json: `{"matcher":"ShouldMatch","value":"^a"}`,
			yaml: "{matcher: ShouldMatch, value: ^a}", want: Cond{Op: "ShouldMatch", Arg: "^a"}},
		{name: "unknown matcher", json: `{"matcher":"Nope","value":"a"}`,
			yaml: "{matcher: Nope, value: a}", wantErr: true},
		{name: "bad regex", json: `{"matcher":"ShouldMatch","value":"("}`,
			yaml: "{matcher: ShouldMatch, value: (}", wantErr: true},
	} {
		var fromJSON, fromYAML Cond
		errJ := codec.Unmarshal([]byte(tc.json), &fromJSON)
		errY := yaml.Unmarshal([]byte(tc.yaml), &fromYAML)
		if tc.wantErr {
			if errJ == nil || errY == nil {
				t.Errorf("%s: want errors, got %v / %v", tc.name, errJ, errY)
			}
			continue
		}
		if errJ != nil || errY != nil || fromJSON != tc.want || fromYAML != tc.want {
			t.Errorf("%s: got %+v (%v) / %+v (%v), want %+v",
				tc.name, fromJSON, errJ, fromYAML, errY, tc.want)
		}
	}

	var c Cond
	if err := codec.Unmarshal([]byte(`null`), &c); err != nil || c != Equal("") {
		t.Fatalf("null is an empty default condition, got %+v %v", c, err)
	}
}

func TestCondYAMLShortForm(t *testing.T) {
	out, err := yaml.Marshal(map[string]Cond{
		"a": Equal("GET"),
		"b": {Op: "ShouldMatch", Arg: "x\ny"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "a: GET\nb:\n    matcher: ShouldMatch\n    value: \"x\\ny\"\n"
	if string(out) != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}

func TestOneOrMany(t *testing.T) {
	var h Headers
	err := codec.Unmarshal([]byte(`{"A":"1","B":["2","3"],"C":null,"D":[]}`), &h)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(h["A"], ",") != "1" || strings.Join(h["B"], ",") != "2,3" {
		t.Fatalf("got %v", h)
	}
	if len(h["C"]) != 1 || h["C"][0] != "" {
		t.Fatalf("null reads as one empty value, got %#v", h["C"])
	}
	if h["D"] == nil || len(h["D"]) != 0 {
		t.Fatalf("[] reads as an empty list, got %#v", h["D"])
	}

	var m CondMap
	if err := yaml.Unmarshal([]byte("X: [a, {matcher: ShouldStartWith, value: b}]\nY: c\n"), &m); err != nil {
		t.Fatal(err)
	}
	if len(m["X"]) != 2 || m["X"][1].Op != "ShouldStartWith" ||
		!slices.Equal(m["Y"], []Cond{Equal("c")}) {
		t.Fatalf("got %+v", m)
	}
}

func TestCondMapTest(t *testing.T) {
	m := CondMap{"X": {Equal("a"), {Op: "ShouldStartWith", Arg: "b"}}}
	for _, tc := range []struct {
		values map[string][]string
		ok     bool
	}{
		{map[string][]string{"X": {"bz", "a"}}, true},
		{map[string][]string{"X": {"a"}}, false}, // fewer values than conditions
		{map[string][]string{"X": {"a", "c"}}, false},
		{map[string][]string{"Y": {"a", "b"}}, false},
		{nil, false},
	} {
		if got := m.test(tc.values); got != tc.ok {
			t.Errorf("Test(%v) = %v, want %v", tc.values, got, tc.ok)
		}
	}
	if !CondMap(nil).test(nil) {
		t.Fatal("an empty map matches anything")
	}
}
