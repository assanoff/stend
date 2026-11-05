package mock

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"

	"github.com/assanoff/stend/internal/mock/codec"
)

// Op names the comparison a Cond applies. The names are part of the mock
// file format ("matcher" in YAML and JSON).
type Op string

// DefaultOp is the comparison of a condition written as a bare string.
const DefaultOp Op = "ShouldEqual"

// Operators that take a regular expression.
const (
	opMatch    Op = "ShouldMatch"
	opNotMatch Op = "ShouldNotMatch"
)

type operator struct {
	op   Op
	test func(got, want string) bool
}

// operators lists every comparison in the order the mock editor offers
// them. Numeric "almost equal" checks never succeed: conditions always
// compare text.
var operators = []operator{
	{DefaultOp, func(g, w string) bool { return g == w }},
	{"ShouldNotEqual", func(g, w string) bool { return g != w }},
	{opMatch, func(g, w string) bool { return matchesPattern(g, w) }},
	{opNotMatch, func(g, w string) bool { return !matchesPattern(g, w) }},
	{"ShouldContainSubstring", strings.Contains},
	{"ShouldNotContainSubstring", negate(strings.Contains)},
	{"ShouldStartWith", strings.HasPrefix},
	{"ShouldNotStartWith", negate(strings.HasPrefix)},
	{"ShouldEndWith", strings.HasSuffix},
	{"ShouldNotEndWith", negate(strings.HasSuffix)},
	{"ShouldBeEmpty", func(g, _ string) bool { return g == "" }},
	{"ShouldNotBeEmpty", func(g, _ string) bool { return g != "" }},
	{"ShouldAlmostEqual", never},
	{"ShouldNotAlmostEqual", never},
	{"ShouldResemble", func(g, w string) bool { return g == w }},
	{"ShouldNotResemble", func(g, w string) bool { return g != w }},
	{"ShouldEqualJSON", sameJSON},
}

var operatorByName = func() map[Op]func(string, string) bool {
	m := make(map[Op]func(string, string) bool, len(operators))
	for _, o := range operators {
		m[o.op] = o.test
	}
	return m
}()

// Ops returns the names of all comparisons in presentation order.
func Ops() []Op {
	names := make([]Op, len(operators))
	for i, o := range operators {
		names[i] = o.op
	}
	return names
}

func negate(f func(string, string) bool) func(string, string) bool {
	return func(g, w string) bool { return !f(g, w) }
}

func never(string, string) bool { return false }

// patterns caches compiled regular expressions by source. An invalid
// pattern is cached as a nil entry.
var patterns sync.Map

func compiled(pattern string) *regexp.Regexp {
	if re, ok := patterns.Load(pattern); ok {
		return re.(*regexp.Regexp)
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		re = nil
	}
	patterns.Store(pattern, re)
	return re
}

// matchesPattern reports whether s matches pattern. An invalid pattern
// matches nothing.
func matchesPattern(s, pattern string) bool {
	re := compiled(pattern)
	return re != nil && re.MatchString(s)
}

// sameJSON reports whether two texts are JSON documents with the same
// canonical encoding. Either side failing to parse is a mismatch.
func sameJSON(got, want string) bool {
	w, err := canonicalJSON(want)
	if err != nil {
		return false
	}
	g, err := canonicalJSON(got)
	return err == nil && bytes.Equal(g, w)
}

func canonicalJSON(text string) ([]byte, error) {
	v, err := codec.ParseAny([]byte(text))
	if err != nil {
		return nil, err
	}
	return codec.Marshal(v)
}

// Cond is one condition on a text value: a comparison and its operand.
type Cond struct {
	Op  Op     `json:"matcher"`
	Arg string `json:"value"`
}

// Equal returns the default condition: the value equals s.
func Equal(s string) Cond {
	return Cond{Op: DefaultOp, Arg: s}
}

// Valid reports an error for an unknown comparison or a regular expression
// that does not compile.
func (c Cond) Valid() error {
	if _, ok := operatorByName[c.Op]; !ok {
		return fmt.Errorf("invalid matcher %q", c.Op)
	}
	if c.Op == opMatch || c.Op == opNotMatch {
		if compiled(c.Arg) == nil {
			return fmt.Errorf("invalid regular expression provided to %q operator: %v",
				c.Op, c.Arg)
		}
	}
	return nil
}

// Test reports whether s satisfies the condition.
func (c Cond) Test(s string) bool {
	test, ok := operatorByName[c.Op]
	if !ok {
		slog.Error("Invalid matcher", "matcher", c.Op)
		return false
	}
	return test(s, c.Arg)
}

// condFields is the object form of a Cond on the wire.
type condFields struct {
	Op  string `json:"matcher" yaml:"matcher"`
	Arg string `json:"value" yaml:"value"`
}

// UnmarshalJSONFrom accepts a bare string (the default comparison), null
// (an empty string) or a {matcher, value} object, which is validated.
func (c *Cond) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	switch dec.PeekKind() {
	case '"', 'n':
		var s string
		if err := json.UnmarshalDecode(dec, &s); err != nil {
			return err
		}
		*c = Equal(s)
		return nil
	}
	var f condFields
	if err := json.UnmarshalDecode(dec, &f); err != nil {
		return err
	}
	*c = Cond{Op: Op(f.Op), Arg: f.Arg}
	return c.Valid()
}

// UnmarshalYAML accepts a scalar (the default comparison) or a
// {matcher, value} mapping, which is validated.
func (c *Cond) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if n.Decode(&s) == nil {
		*c = Equal(s)
		return nil
	}
	var f condFields
	if err := n.Decode(&f); err != nil {
		return err
	}
	*c = Cond{Op: Op(f.Op), Arg: f.Arg}
	return c.Valid()
}

// condYAML is the mapping form written to YAML. Both members are flow
// scalars: a multi-line operand is written double-quoted.
type condYAML struct {
	Op  Op     `yaml:"matcher,flow"`
	Arg string `yaml:"value,flow"`
}

// MarshalYAML writes a default condition as a bare scalar, so a saved mock
// file keeps the short form people write by hand.
func (c Cond) MarshalYAML() (any, error) {
	if c.Op == "" || c.Op == DefaultOp {
		return c.Arg, nil
	}
	return condYAML(c), nil
}

// OneOrMany is a list that may also be written as its single element.
type OneOrMany[T any] []T

// UnmarshalJSONFrom accepts an array or a single element (null included).
func (l *OneOrMany[T]) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if dec.PeekKind() == '[' {
		var items []T
		if err := json.UnmarshalDecode(dec, &items); err != nil {
			return err
		}
		*l = items
		return nil
	}
	var one T
	if err := json.UnmarshalDecode(dec, &one); err != nil {
		return err
	}
	*l = OneOrMany[T]{one}
	return nil
}

// UnmarshalYAML accepts a sequence or a single element.
func (l *OneOrMany[T]) UnmarshalYAML(n *yaml.Node) error {
	target := n
	if target.Kind == yaml.AliasNode && target.Alias != nil {
		target = target.Alias
	}
	if target.Kind == yaml.SequenceNode {
		var items []T
		if err := n.Decode(&items); err != nil {
			return err
		}
		*l = items
		return nil
	}
	var one T
	if err := n.Decode(&one); err != nil {
		return err
	}
	*l = OneOrMany[T]{one}
	return nil
}

// CondMap holds conditions on a multi-valued field set such as headers or
// query parameters: each named field must be present and every condition
// of a name must hold for at least one of its values.
type CondMap map[string]OneOrMany[Cond]

// Test reports whether values satisfy the map. A map naming more fields
// than values has, or a list with more conditions than the field has
// values, never matches.
func (m CondMap) Test(values map[string][]string) bool {
	if len(m) > len(values) {
		return false
	}
	for name, conds := range m {
		got, ok := values[name]
		if !ok || !anyValue(conds, got) {
			return false
		}
	}
	return true
}

func anyValue(conds []Cond, values []string) bool {
	if len(conds) > len(values) {
		return false
	}
	for _, c := range conds {
		if !slices.ContainsFunc(values, c.Test) {
			return false
		}
	}
	return true
}
