package hurl

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestExpandMatrix_Cartesian(t *testing.T) {
	m := []MatrixVar{
		{Name: "locale", Values: []string{"en", "de"}},
		{Name: "channel", Values: []string{"push", "sms"}},
	}
	variants, dropped := ExpandMatrix(m)
	if dropped != 0 {
		t.Fatalf("dropped=%d, want 0", dropped)
	}
	if len(variants) != 4 {
		t.Fatalf("want 4 variants, got %d: %+v", len(variants), variants)
	}
	// deterministic order: the first variable changes slowest
	wantLabels := []string{
		"locale=en, channel=push",
		"locale=en, channel=sms",
		"locale=de, channel=push",
		"locale=de, channel=sms",
	}
	for i, w := range wantLabels {
		if variants[i].Label != w {
			t.Errorf("variant %d: label %q, want %q", i, variants[i].Label, w)
		}
	}
	// Vars are usable as ExtraVars (name=value)
	if got := variants[0].Vars; len(got) != 2 || got[0] != "locale=en" || got[1] != "channel=push" {
		t.Errorf("wrong Vars[0]: %v", variants[0].Vars)
	}
}

func TestExpandMatrix_Empty(t *testing.T) {
	if v, d := ExpandMatrix(nil); v != nil || d != 0 {
		t.Fatalf("empty matrix → (nil,0), got (%v,%d)", v, d)
	}
	// a variable without values is ignored
	if v, _ := ExpandMatrix([]MatrixVar{{Name: "x"}}); v != nil {
		t.Fatalf("a variable without values must be ignored: %v", v)
	}
}

func TestExpandMatrix_Cap(t *testing.T) {
	// 10 × 10 = 100 > MaxMatrixVariants(64) → truncation + dropped
	vals := make([]string, 10)
	for i := range vals {
		vals[i] = string(rune('a' + i))
	}
	m := []MatrixVar{{Name: "a", Values: vals}, {Name: "b", Values: vals}}
	variants, dropped := ExpandMatrix(m)
	if len(variants) != MaxMatrixVariants {
		t.Fatalf("want truncation to %d, got %d", MaxMatrixVariants, len(variants))
	}
	if dropped != 100-MaxMatrixVariants {
		t.Fatalf("dropped=%d, want %d", dropped, 100-MaxMatrixVariants)
	}
}

func TestMatrixSummary(t *testing.T) {
	m := []MatrixVar{{Name: "locale", Values: []string{"en", "de"}}, {Name: "channel", Values: []string{"push"}}}
	got := MatrixSummary(m)
	if !strings.Contains(got, "locale ∈ {en, de}") || !strings.Contains(got, "channel ∈ {push}") {
		t.Fatalf("wrong summary: %q", got)
	}
}

func TestFilterMatrix_AppEnv(t *testing.T) {
	m := []MatrixVar{
		{Name: "locale", Values: []string{"en", "de"}},
		{Name: "FLAG_X", Values: []string{"on", "off"}},
	}
	hurlVars, appEnv := FilterMatrix(m, []string{"FLAG_X"})
	if len(hurlVars) != 1 || hurlVars[0].Name != "locale" {
		t.Fatalf("wrong hurlVars: %+v", hurlVars)
	}
	if len(appEnv) != 1 || appEnv[0].Name != "FLAG_X" {
		t.Fatalf("wrong appEnv: %+v", appEnv)
	}
}

// TestReadConf_AppEnv: the `env =` key is parsed into Suite.AppEnv.
func TestReadConf_AppEnv(t *testing.T) {
	root := t.TempDir()
	conf := "before = none\nenv = FLAG_X, LOCALE\n[matrix]\nFLAG_X = on, off\n"
	writeFile(t, filepath.Join(root, "tests", "01.foo", "01.a.hurl"), "")
	writeFile(t, filepath.Join(root, "tests", "01.foo", "suite.conf"), conf)
	col, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	s := col.Suites[0]
	if len(s.AppEnv) != 2 || s.AppEnv[0] != "FLAG_X" || s.AppEnv[1] != "LOCALE" {
		t.Fatalf("AppEnv not parsed: %+v", s.AppEnv)
	}
}

// TestReadConf_MatrixEmptyValue: "" is an empty value of a matrix variable,
// alone or among others; a value left out is none, as before.
func TestReadConf_MatrixEmptyValue(t *testing.T) {
	tests := []struct {
		line    string
		vars    [][]string // of each variant
		summary string
	}{
		{`KEY = ""`, [][]string{{"KEY="}}, `KEY ∈ {""}`},
		{`KEY = "", abc`, [][]string{{"KEY="}, {"KEY=abc"}},
			`KEY ∈ {"", abc}`},
		{`KEY =`, nil, ""},
		{`KEY = a,, b,`, [][]string{{"KEY=a"}, {"KEY=b"}}, "KEY ∈ {a, b}"},
	}
	for _, tt := range tests {
		t.Run(tt.line, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "suite.conf"),
				"[matrix]\n"+tt.line+"\n")
			m, err := LoadMatrix(dir)
			if err != nil {
				t.Fatal(err)
			}
			variants, _ := ExpandMatrix(m)
			var got [][]string
			for _, v := range variants {
				got = append(got, v.Vars)
			}
			if !reflect.DeepEqual(got, tt.vars) {
				t.Errorf("variants %q, want %q", got, tt.vars)
			}
			if got := MatrixSummary(m); got != tt.summary {
				t.Errorf("summary %q, want %q", got, tt.summary)
			}
		})
	}
}

// TestReadConf_Matrix: the [matrix] section of suite.conf is parsed into
// Suite.Matrix, and before/between are still read.
func TestReadConf_Matrix(t *testing.T) {
	root := t.TempDir()
	conf := `before = truncate-restart:orders
between = none

# vary the locale and the channel
[matrix]
locale = de, fr, en
channel = push, sms
`
	writeFile(t, filepath.Join(root, "tests", "01.foo", "01.a.hurl"), "")
	writeFile(t, filepath.Join(root, "tests", "01.foo", "suite.conf"), conf)

	col, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	s := col.Suites[0]
	if s.Before != "truncate-restart:orders" || s.Between != "none" {
		t.Errorf("wrong before/between: %+v", s)
	}
	if len(s.Matrix) != 2 {
		t.Fatalf("want 2 matrix variables, got %d: %+v", len(s.Matrix), s.Matrix)
	}
	if s.Matrix[0].Name != "locale" || len(s.Matrix[0].Values) != 3 || s.Matrix[0].Values[2] != "en" {
		t.Errorf("wrong matrix[0]: %+v", s.Matrix[0])
	}
	if s.Matrix[1].Name != "channel" || len(s.Matrix[1].Values) != 2 {
		t.Errorf("wrong matrix[1]: %+v", s.Matrix[1])
	}
	// expansion yields 3×2 = 6 variants
	if v, _ := ExpandMatrix(s.Matrix); len(v) != 6 {
		t.Errorf("want 6 variants, got %d", len(v))
	}
}

// TestExpandMatrix_CapKeepsVariables: every variant that is left has all the
// variables: hurl would fail without one, or take its value from vars.env.
func TestExpandMatrix_CapKeepsVariables(t *testing.T) {
	digits := strings.Split("0123456789", "")
	variants, dropped := ExpandMatrix([]MatrixVar{{Name: "a", Values: digits},
		{Name: "b", Values: digits}, {Name: "c", Values: []string{"x", "y"}}})
	if len(variants) != MaxMatrixVariants || dropped != 200-MaxMatrixVariants {
		t.Fatalf("got %d variants, %d dropped, want %d, %d", len(variants),
			dropped, MaxMatrixVariants, 200-MaxMatrixVariants)
	}
	for _, v := range variants {
		if len(v.Vars) != 3 {
			t.Fatalf("variant %q has the variables %q, want a, b and c", v.Label, v.Vars)
		}
	}
	last := variants[len(variants)-1].Label
	if first := variants[0].Label; first != "a=0, b=0, c=x" || last != "a=3, b=1, c=y" {
		t.Errorf("first %q, last %q, want a=0, b=0, c=x and a=3, b=1, c=y", first, last)
	}
}
