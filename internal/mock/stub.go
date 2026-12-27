package mock

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Stub is one mock: what a request must look like (Expect) and how to
// answer it. Exactly one way of answering is expected: a fixed Reply, a
// Script that renders the reply, or a Forward to a real upstream.
//
// The field order is the order of the mock file format.
type Stub struct {
	Expect  Expect   `json:"request" yaml:"request"`
	Reply   *Reply   `json:"response,omitzero" yaml:"response,omitempty"`
	Quota   *Quota   `json:"context,omitzero" yaml:"context,omitempty"`
	Meta    *Meta    `json:"state,omitzero" yaml:"state,omitempty"`
	Script  *Script  `json:"dynamic_response,omitzero" yaml:"dynamic_response,omitempty"`
	Forward *Forward `json:"proxy,omitzero" yaml:"proxy,omitempty"`
}

// Expect lists the conditions a request must meet.
type Expect struct {
	Path    Cond      `json:"path" yaml:"path"`
	Method  Cond      `json:"method" yaml:"method"`
	Body    *BodyCond `json:"body,omitzero" yaml:"body,omitempty"`
	Query   CondMap   `json:"query_params,omitempty" yaml:"query_params,omitempty"`
	Headers CondMap   `json:"headers,omitempty" yaml:"headers,omitempty"`
}

// Reply is a fixed HTTP answer. A zero Status is sent as 200.
type Reply struct {
	Body    string  `json:"body,omitempty" yaml:"body,omitempty"`
	Status  int     `json:"status" yaml:"status"`
	Delay   Delay   `json:"delay" yaml:"delay,omitempty"`
	Headers Headers `json:"headers,omitempty" yaml:"headers,omitempty"`
}

// Script renders the reply with a template or Lua engine.
type Script struct {
	Engine Engine `json:"engine" yaml:"engine"`
	Source string `json:"script" yaml:"script"`
}

// Forward relays the request to Host and returns the upstream answer.
type Forward struct {
	Host           string  `json:"host" yaml:"host"`
	Delay          Delay   `json:"delay" yaml:"delay,omitempty"`
	FollowRedirect bool    `json:"follow_redirect,omitzero" yaml:"follow_redirect,omitempty"`
	SkipVerifyTLS  bool    `json:"skip_verify_tls,omitzero" yaml:"skip_verify_tls,omitempty"`
	KeepHost       bool    `json:"keep_host,omitzero" yaml:"keep_host,omitempty"`
	Headers        Headers `json:"headers,omitempty" yaml:"headers,omitempty"`
}

// Quota limits how many times a stub answers. Zero means no limit.
type Quota struct {
	Times int `json:"times,omitzero" yaml:"times,omitempty"`
}

// Meta is the runtime state the server keeps for a stub.
type Meta struct {
	ID      string    `json:"id" yaml:"id"`
	Hits    int       `json:"times_count" yaml:"times_count"`
	Locked  bool      `json:"locked" yaml:"locked"`
	Created time.Time `json:"creation_date" yaml:"creation_date"`
}

// Headers maps header names to values; a single value may be written
// without a list.
type Headers map[string]OneOrMany[string]

// Engine names a script engine.
type Engine string

// Script engines. go_template is an alias of go_template_yaml.
const (
	EngineGoTemplate     Engine = "go_template"
	EngineGoTemplateYAML Engine = "go_template_yaml"
	EngineGoTemplateJSON Engine = "go_template_json"
	EngineLua            Engine = "lua"
)

// Engines lists the known script engines.
func Engines() []Engine {
	return []Engine{EngineGoTemplate, EngineGoTemplateYAML, EngineGoTemplateJSON, EngineLua}
}

// Known reports whether e names a script engine.
func (e Engine) Known() bool {
	return slices.Contains(Engines(), e)
}

// Kind reports how the stub answers: "dynamic", "proxy" or "static". A
// stub carrying several answers prefers the script, then the forward.
func (s *Stub) Kind() string {
	switch {
	case s.Script != nil:
		return "dynamic"
	case s.Forward != nil:
		return "proxy"
	}
	return "static"
}

// stubError reports a stub Prepare rejects. The messages are sentences
// returned as is by the admin API.
type stubError string

func (e stubError) Error() string { return string(e) }

const (
	errNoAnswer     stubError = "The route must define at least a response, a dynamic response or a proxy"
	errManyAnswers  stubError = "The route must define either a response, a dynamic response or a proxy, not multiple of them"
	errNegativeTime stubError = "The times field in mock context must be greater than or equal to 0"
)

// Prepare checks a stub before it is stored and fills the defaults: a blank
// path or method matches anything.
func (s *Stub) Prepare() error {
	if s.Reply == nil && s.Script == nil && s.Forward == nil {
		return errNoAnswer
	}
	// Only all three at once are refused: of two answers Kind picks one.
	if s.Reply != nil && s.Script != nil && s.Forward != nil {
		return errManyAnswers
	}
	s.Expect.Path = orAnything(s.Expect.Path)
	s.Expect.Method = orAnything(s.Expect.Method)
	if s.Script != nil && !s.Script.Engine.Known() {
		return stubError(fmt.Sprintf(
			"The dynamic response engine must be one of the following: %v", Engines()))
	}
	if s.Quota != nil && s.Quota.Times < 0 {
		return errNegativeTime
	}
	return nil
}

func orAnything(c Cond) Cond {
	c.Arg = strings.TrimSpace(c.Arg)
	if c.Arg == "" {
		return Cond{Op: opMatch, Arg: ".*"}
	}
	return c
}

// matches reports whether a captured request meets every condition.
func (e *Expect) matches(req *Incoming) bool {
	return e.Method.test(req.Method) &&
		e.Path.test(req.Path) &&
		e.Headers.test(req.Headers) &&
		e.Query.test(req.QueryParams) &&
		(e.Body == nil || e.Body.test(req.Headers, req.BodyString))
}

// exhausted reports whether the stub already answered its quota.
func (s *Stub) exhausted() bool {
	return s.Quota != nil && s.Quota.Times > 0 && s.hits() >= s.Quota.Times
}

func (s *Stub) hits() int {
	if s.Meta == nil {
		return 0
	}
	return s.Meta.Hits
}

// id returns the stub ID, or "" before the stub is stored.
func (s *Stub) id() string {
	if s.Meta == nil {
		return ""
	}
	return s.Meta.ID
}

// fulfilled reports whether a stub with a quota was called exactly that
// many times; a stub without a quota always is.
func (s *Stub) fulfilled() bool {
	return s.Quota == nil || s.Quota.Times <= 0 || s.hits() == s.Quota.Times
}

// copyState returns a shallow copy of s with its own Meta, so the copy can
// be read while the store keeps counting hits on the original.
func (s *Stub) copyState() *Stub {
	c := *s
	if s.Meta != nil {
		m := *s.Meta
		c.Meta = &m
	}
	return &c
}

// copyStubs returns a copy (copyState) of each of stubs.
func copyStubs(stubs []*Stub) []*Stub {
	out := make([]*Stub, len(stubs))
	for i, st := range stubs {
		out[i] = st.copyState()
	}
	return out
}

// Delay is a fixed pause (Min == Max) or a random one in [Min, Max).
type Delay struct {
	Min time.Duration `yaml:"min,omitempty"`
	Max time.Duration `yaml:"max,omitempty"`
}

func (d *Delay) set(lo, hi time.Duration) error {
	if lo < 0 || hi < lo {
		return fmt.Errorf("invalid delay range: min => %v, max => %v", lo, hi)
	}
	d.Min, d.Max = lo, hi
	return nil
}

// Pick returns the pause to apply.
func (d Delay) Pick() time.Duration {
	if d.Max > d.Min {
		return d.Min + rand.N(d.Max-d.Min)
	}
	return d.Min
}

// delayRange is the YAML object form of a Delay (durations as text).
type delayRange Delay

// nanos is the JSON object form of a Delay, in nanoseconds.
type nanos struct {
	Min int64 `json:"min,omitzero"`
	Max int64 `json:"max,omitzero"`
}

// MarshalJSONTo writes {min, max} in nanoseconds, omitting zero bounds.
func (d Delay) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, nanos{Min: int64(d.Min), Max: int64(d.Max)})
}

// UnmarshalJSONFrom accepts nanoseconds (a fixed pause) or {min, max}.
func (d *Delay) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	raw, err := dec.ReadValue()
	if err != nil {
		return err
	}
	var fixed int64
	if json.Unmarshal(raw, &fixed) == nil {
		return d.set(time.Duration(fixed), time.Duration(fixed))
	}
	var r nanos
	if err := json.Unmarshal(raw, &r, dec.Options()); err != nil {
		return err
	}
	return d.set(time.Duration(r.Min), time.Duration(r.Max))
}

// UnmarshalYAML accepts a duration string (a fixed pause) or {min, max}.
func (d *Delay) UnmarshalYAML(n *yaml.Node) error {
	var fixed time.Duration
	if n.Decode(&fixed) == nil {
		return d.set(fixed, fixed)
	}
	var r delayRange
	if err := n.Decode(&r); err != nil {
		return err
	}
	return d.set(r.Min, r.Max)
}
