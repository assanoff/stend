package scenario

import (
	"strings"
	"testing"
)

func TestCompile_ConcatRefAndInline(t *testing.T) {
	s := &Scenario{
		Name:        "flow",
		Description: "e2e check\nsecond line",
		Vars:        map[string]string{"host": "localhost:8080", "user": "42"},
		Steps: []Step{
			{Name: "seed", Ref: "tests/01.foo/01.a.hurl"},
			{Name: "check", Hurl: "GET http://{{host}}/x\nHTTP 200\n"},
			{Ref: "empty.hurl"}, // empty body is skipped
		},
	}
	resolve := func(ref string) (string, error) {
		switch ref {
		case "tests/01.foo/01.a.hurl":
			return "POST http://{{host}}/seed\nHTTP 200\n", nil
		case "empty.hurl":
			return "   \n", nil
		}
		return "", nil
	}

	out, err := Compile(s, resolve)
	if err != nil {
		t.Fatal(err)
	}
	// header + description
	for _, want := range []string{"# scenario: flow", "# e2e check", "# second line"} {
		if !strings.Contains(out.Hurl, want) {
			t.Errorf("missing %q in:\n%s", want, out.Hurl)
		}
	}
	// both non-empty steps are spliced in, in order; separators carry labels
	if !strings.Contains(out.Hurl, "step 1: seed") || !strings.Contains(out.Hurl, "POST http://{{host}}/seed") {
		t.Errorf("ref step not spliced in:\n%s", out.Hurl)
	}
	if !strings.Contains(out.Hurl, "step 2: check") || !strings.Contains(out.Hurl, "GET http://{{host}}/x") {
		t.Errorf("inline step not spliced in:\n%s", out.Hurl)
	}
	if strings.Contains(out.Hurl, "step 3") {
		t.Errorf("an empty step must not be included:\n%s", out.Hurl)
	}
	if i1, i2 := strings.Index(out.Hurl, "step 1"), strings.Index(out.Hurl, "step 2"); i1 > i2 {
		t.Errorf("wrong step order")
	}
	// vars.env has sorted keys
	if out.Vars != "host=localhost:8080\nuser=42\n" {
		t.Errorf("wrong vars.env: %q", out.Vars)
	}
}

func TestCompile_RefWithoutResolver(t *testing.T) {
	s := &Scenario{Steps: []Step{{Ref: "tests/x.hurl"}}}
	if _, err := Compile(s, nil); err == nil {
		t.Error("want an error: ref without a resolver")
	}
}
