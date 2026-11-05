package scenario

import (
	"reflect"
	"testing"

	"github.com/assanoff/stend/internal/plugins/scenario/templates"
)

// getter builds a func(string)string over a map, mimicking r.FormValue.
func getter(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestParseFormToScenario(t *testing.T) {
	fd := parseForm(getter(map[string]string{
		"service":     "svc",
		"name":        "flow",
		"description": "demo",
		"vars":        "host=localhost:8080\n# comment\nstend_host=localhost:8081",
		"s0_kind":     "ref",
		"s0_name":     "seed",
		"s0_ref":      "tests/01.a/01.a.hurl",
		"s1_kind":     "hurl",
		"s1_hurl":     "GET http://{{host}}/x\nHTTP 200\n",
		"s2_kind":     "hurl", // a completely empty step: toScenario must drop it
		// no s3_kind → step parsing stops
	}))

	if fd.Service != "svc" || fd.Name != "flow" || fd.Description != "demo" {
		t.Fatalf("form header parsed wrong: %+v", fd)
	}
	if len(fd.Steps) != 3 {
		t.Fatalf("want 3 steps in the form, got %d", len(fd.Steps))
	}

	s := fd.toScenario()
	if len(s.Steps) != 2 {
		t.Fatalf("empty step not dropped: %d steps", len(s.Steps))
	}
	if !s.Steps[0].IsRef() || s.Steps[0].Ref != "tests/01.a/01.a.hurl" || s.Steps[0].Name != "seed" {
		t.Errorf("wrong ref step: %+v", s.Steps[0])
	}
	if s.Steps[1].IsRef() || s.Steps[1].Hurl == "" {
		t.Errorf("wrong inline step: %+v", s.Steps[1])
	}
	if !reflect.DeepEqual(s.Vars, map[string]string{"host": "localhost:8080", "stend_host": "localhost:8081"}) {
		t.Errorf("vars parsed wrong: %v", s.Vars)
	}
}

func TestReorderSteps(t *testing.T) {
	mk := func(names ...string) []templates.StepView {
		out := make([]templates.StepView, len(names))
		for i, n := range names {
			out[i] = templates.StepView{Index: i, Kind: "hurl", Name: n}
		}
		return out
	}
	names := func(steps []templates.StepView) []string {
		out := make([]string, len(steps))
		for i, s := range steps {
			out[i] = s.Name
		}
		return out
	}

	got := reorderSteps(mk("a", "b", "c"), "2,0,1")
	if !reflect.DeepEqual(names(got), []string{"c", "a", "b"}) {
		t.Errorf("reorder: %v", names(got))
	}
	// empty order → unchanged
	if got := reorderSteps(mk("a", "b"), ""); !reflect.DeepEqual(names(got), []string{"a", "b"}) {
		t.Errorf("empty order changed the order: %v", names(got))
	}
	// broken/partial order: junk and duplicates are ignored, missing ones are appended
	if got := reorderSteps(mk("a", "b", "c"), "2,x,2,9"); !reflect.DeepEqual(names(got), []string{"c", "a", "b"}) {
		t.Errorf("junk tolerance: %v", names(got))
	}
}
