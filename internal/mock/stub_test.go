package mock

import (
	"testing"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/assanoff/stend/internal/mock/codec"
)

func TestPrepare(t *testing.T) {
	st := &Stub{
		Expect: Expect{Path: Equal("  /x  "), Method: Cond{Op: "ShouldMatch", Arg: " "}},
		Reply:  &Reply{},
	}
	if err := st.Prepare(); err != nil {
		t.Fatal(err)
	}
	if st.Expect.Path != Equal("/x") {
		t.Fatalf("path is trimmed, got %+v", st.Expect.Path)
	}
	if st.Expect.Method != (Cond{Op: "ShouldMatch", Arg: ".*"}) {
		t.Fatalf("blank method matches anything, got %+v", st.Expect.Method)
	}

	for name, bad := range map[string]*Stub{
		"no answer": {},
		"three answers": {Reply: &Reply{}, Forward: &Forward{},
			Script: &Script{Engine: EngineLua}},
		"engine":         {Script: &Script{Engine: "perl"}},
		"negative times": {Reply: &Reply{}, Quota: &Quota{Times: -1}},
	} {
		if bad.Prepare() == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	two := &Stub{Reply: &Reply{}, Script: &Script{Engine: EngineGoTemplateJSON}}
	if err := two.Prepare(); err != nil || two.Kind() != "dynamic" {
		t.Fatalf("two answers are accepted, the script wins: %v %s", err, two.Kind())
	}
}

func TestDelayDecoding(t *testing.T) {
	for in, want := range map[string]Delay{
		`50000000`:              {Min: 50 * time.Millisecond, Max: 50 * time.Millisecond},
		`{"min":1,"max":2}`:     {Min: 1, Max: 2},
		`{"max":2}`:             {Max: 2},
		`null`:                  {},
		`{"MIN":3,"MAX":3}`:     {Min: 3, Max: 3},
		`{"min":"1s","max":""}`: {Min: -1},
		`{"min":5,"max":1}`:     {Min: -1},
		`"50ms"`:                {Min: -1},
		`1.5`:                   {Min: -1},
	} {
		var d Delay
		err := codec.Unmarshal([]byte(in), &d)
		if want.Min < 0 {
			if err == nil {
				t.Errorf("%s: want an error, got %+v", in, d)
			}
			continue
		}
		if err != nil || d != want {
			t.Errorf("%s: got %+v %v, want %+v", in, d, err, want)
		}
	}

	var d Delay
	if err := yaml.Unmarshal([]byte("250ms"), &d); err != nil || d.Min != 250*time.Millisecond {
		t.Fatalf("got %+v %v", d, err)
	}
	if err := yaml.Unmarshal([]byte("{min: 1s, max: 2s}"), &d); err != nil || d.Max != 2*time.Second {
		t.Fatalf("got %+v %v", d, err)
	}
	if err := yaml.Unmarshal([]byte("{min: 2s, max: 1s}"), &d); err == nil {
		t.Fatal("an inverted range is rejected")
	}
}

func TestReplyJSON(t *testing.T) {
	out, err := codec.Marshal(Stub{Reply: &Reply{Status: 200}, Quota: &Quota{}})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"request":{"path":{"matcher":"","value":""},"method":{"matcher":"","value":""}},` +
		`"response":{"status":200,"delay":{}},"context":{}}`
	if string(out) != want {
		t.Fatalf("got  %s\nwant %s", out, want)
	}
	out, _ = codec.Marshal(Delay{Min: 5, Max: 5})
	if string(out) != `{"min":5,"max":5}` {
		t.Fatalf("got %s", out)
	}
}

func TestDelayPick(t *testing.T) {
	fixed := Delay{Min: time.Second, Max: time.Second}
	if fixed.Pick() != time.Second {
		t.Fatal("fixed delay")
	}
	inverted := Delay{Min: time.Second}
	if inverted.Pick() != time.Second {
		t.Fatal("a missing max keeps the min")
	}
	r := Delay{Min: time.Millisecond, Max: 2 * time.Millisecond}
	for range 100 {
		if d := r.Pick(); d < r.Min || d >= r.Max {
			t.Fatalf("%v outside [%v, %v)", d, r.Min, r.Max)
		}
	}
}

func TestStubYAMLLayout(t *testing.T) {
	st := Stub{
		Expect: Expect{
			Method:  Equal("GET"),
			Path:    Cond{Op: "ShouldMatch", Arg: "^/a$"},
			Headers: CondMap{"A": {{Op: "ShouldStartWith", Arg: "x"}}, "B": {Equal("w")}},
		},
		Reply: &Reply{Status: 200, Body: "ok", Delay: Delay{Min: time.Second, Max: time.Second},
			Headers: Headers{"X": {"1"}}},
	}
	out, err := codec.YAMLTwoSpace(st)
	if err != nil {
		t.Fatal(err)
	}
	// The flow flag of the last condition member carries over to the next
	// header list, which is therefore written in flow style.
	want := `request:
  path:
    matcher: ShouldMatch
    value: ^/a$
  method: GET
  headers:
    A:
      - matcher: ShouldStartWith
        value: x
    B: [w]
response:
  body: ok
  status: 200
  delay:
    min: 1s
    max: 1s
  headers:
    X:
      - "1"
`
	if string(out) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}
