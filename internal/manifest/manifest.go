// Package manifest finds a stend project and reads the files of its .stend/
// directory: workspace.yaml, stend.yaml and local.yaml.
package manifest

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Defaults of the keys that may be left out.
const (
	DefaultDir          = "."
	DefaultReport       = ".stend/state/report"
	DefaultStendService = "stend"
	DefaultStendPort    = 8081
	DefaultCoverDir     = "/covdata"
)

// MaxParallel bounds the copies of the stand of one run, parallel: with more
// than eight a machine spends its time on starting them.
const MaxParallel = 8

// FormatVersion is the version of the format of the manifest that this stend
// reads and stend init writes: the key version. It is not the version of
// stend, and grows only with a change that an older stend would misread.
const FormatVersion = 1

// Manifest is the merged content of a project's files. Values are as
// written: ${VAR} is not expanded yet, and paths are relative to the project
// directory (see Path).
type Manifest struct {
	// Paths are the files the manifest was read from.
	Paths Paths `yaml:"-"`

	// Version is the version of the format, from 1 to FormatVersion (see
	// checkFormat); nil, when no file sets it, is 1.
	Version  *int              `yaml:"version"`
	Project  string            `yaml:"project"`
	Dir      string            `yaml:"dir"`
	Source   Source            `yaml:"source"`
	EnvFiles []string          `yaml:"env_files"`
	Build    Build             `yaml:"build"`
	Compose  Compose           `yaml:"compose"`
	App      App               `yaml:"app"`
	Stend    Stend             `yaml:"stend"`
	Vars     map[string]string `yaml:"vars"`
	Reset    Reset             `yaml:"reset"`
	Coverage *Coverage         `yaml:"coverage"`
	Report   string            `yaml:"report"`
	// Parallel is the number of copies of the stand stend test runs the
	// suites on; nil, when no file sets it, is one.
	Parallel *int `yaml:"parallel"`
	// Needs are the projects whose stands this one needs: the name each has
	// in this stand, and its directory. stend up starts a copy of each
	// first.
	Needs map[string]string `yaml:"needs"`

	origins map[string]Origin
}

// Source is where the application's sources are: a path, or a git
// repository looked up on this machine.
type Source struct {
	Path string `yaml:"-"`
	Git  string `yaml:"git"`
}

// UnmarshalYAML reads a path or { git: <url> }.
func (s *Source) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*s = Source{Path: n.Value}
		return nil
	}
	var v struct {
		Git string `yaml:"git"`
	}
	if err := n.Decode(&v); err != nil {
		return err
	}
	*s = Source{Git: v.Git}
	return nil
}

// Build is the build on the host, before compose builds the images.
type Build struct {
	Run []string          `yaml:"run"`
	Env map[string]string `yaml:"env"`
}

// Compose names the compose files and extra variables for them.
type Compose struct {
	Files []string          `yaml:"files"`
	Env   map[string]string `yaml:"env"`
}

// App is the application under test.
type App struct {
	Service string `yaml:"service"`
	Port    int    `yaml:"port"`
	Health  string `yaml:"health"`
}

// Stend is the stend sidecar of the stand.
type Stend struct {
	Service    string            `yaml:"service"`
	Port       int               `yaml:"port"`
	Image      string            `yaml:"image"`
	Aliases    []string          `yaml:"aliases"`
	Docker     bool              `yaml:"docker"`
	Postgres   map[string]string `yaml:"postgres"`
	Rabbitmq   map[string]string `yaml:"rabbitmq"`
	Centrifugo map[string]string `yaml:"centrifugo"`
	Consumers  []Consumer        `yaml:"consumers"`
}

// Consumer is one entry of the sidecar's consumer-config.yml.
type Consumer struct {
	Name         string `yaml:"name,omitempty"`
	Exchange     string `yaml:"exchange,omitempty"`
	ExchangeType string `yaml:"exchange_type,omitempty"`
	RoutingKey   string `yaml:"routing_key,omitempty"`
	Queue        string `yaml:"queue,omitempty"`
}

// Reset holds the commands of the reset strategies of suite.conf.
type Reset struct {
	Remigrate []Step `yaml:"remigrate"`
}

// Step is a command run in a service of the stand.
type Step struct {
	Service string `yaml:"service"`
	Run     string `yaml:"run"`
}

// Coverage turns on coverage of the application.
type Coverage struct {
	Packages string `yaml:"packages"`
	// Dir is the directory of the coverage counters in the application's
	// container, its GOCOVERDIR.
	Dir string `yaml:"dir"`
}

// Origin is where a value was written. A default value has no file.
type Origin struct {
	File string // absolute path
	Line int
}

// Origin returns where the value of key comes from. Keys are written as in
// the files: "app.port", "stend.postgres.DB_HOST", "reset.remigrate". A list
// is replaced as a whole, so a key inside it gives the origin of the list.
func (m *Manifest) Origin(key string) Origin {
	for {
		if o, ok := m.origins[key]; ok {
			return o
		}
		i := strings.LastIndexAny(key, ".[")
		if i < 0 {
			return Origin{}
		}
		key = key[:i]
	}
}

// OwnOrigin returns where the value of key itself is written; ok is false
// when no file writes it. Unlike Origin it does not take the origin of a
// key above it: with "stend:" and nothing under it, stend.port is not
// written.
func (m *Manifest) OwnOrigin(key string) (o Origin, ok bool) {
	o, ok = m.origins[key]
	return o, ok
}

// Path resolves a path of the manifest against the project directory.
func (m *Manifest) Path(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(m.Paths.Root, p)
}

// Load reads the files of a project, merges them and checks the result.
// Later wins: workspace.yaml, stend.yaml, local.yaml. Maps merge by key,
// everything else is replaced. All problems are reported at once, each
// with its file and key.
func Load(p Paths) (*Manifest, error) {
	l := &loader{origins: map[string]Origin{}}
	files := []string{p.Manifest(), p.Local()}
	if p.Workspace != "" {
		files = slices.Insert(files, 0, p.Workspace)
	}
	var merged *yaml.Node
	var errs []error
	for _, file := range files {
		root, err := readFile(file)
		if errors.Is(err, fs.ErrNotExist) && file == p.Local() {
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p.Rel(file), err))
			continue
		}
		if root == nil {
			continue
		}
		if err := checkFormat(root); err != nil {
			errs = append(errs, fmt.Errorf("%s:%w", p.Rel(file), err))
			continue
		}
		c := checker{file: p.Rel(file)}
		c.check(root, reflect.TypeFor[Manifest](), "")
		errs = append(errs, c.errs...)
		l.file = file
		merged = l.overlay(merged, root, "")
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	m := &Manifest{Paths: p, origins: l.origins}
	if merged != nil {
		if err := merged.Decode(m); err != nil {
			return nil, fmt.Errorf("%s: %w", p.Rel(p.Manifest()), err)
		}
	}
	m.setDefaults()
	if err := m.validate(); err != nil {
		return nil, err
	}
	return m, nil
}

// checkFormat checks the version of the format that a file with the top
// mapping root names, if any. A newer format is the only problem of its
// file that is worth telling: its keys may be unknown here or mean something
// else. The error starts with the line. A version that is not a number is
// left to the checker.
func checkFormat(root *yaml.Node) error {
	i := keyIndex(root, "version")
	if i < 0 {
		return nil
	}
	n := deref(root.Content[i+1])
	var v int
	if n.Tag != "!!int" {
		return nil
	}
	if err := n.Decode(&v); err != nil {
		return fmt.Errorf("%d: version: want a number, got %s", n.Line,
			show(n))
	}
	switch {
	case v < 1:
		return fmt.Errorf("%d: version: %d: want the version of the "+
			"manifest's format, from 1 to %d", n.Line, v, FormatVersion)
	case v > FormatVersion:
		return fmt.Errorf("%d: version: the manifest has the format version "+
			"%d, and this stend knows versions up to %d: update stend",
			n.Line, v, FormatVersion)
	}
	return nil
}

// readFile returns the top mapping of a file, nil for an empty file.
func readFile(file string) (*yaml.Node, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	root := deref(doc.Content[0])
	if root.Tag == "!!null" {
		return nil, nil
	}
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("line %d: want keys and values at the top", root.Line)
	}
	return root, nil
}

// deref follows aliases (*name) to the node they stand for.
func deref(n *yaml.Node) *yaml.Node {
	for n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

// JoinKey appends a map key to a key path, as stend config and the errors
// of the manifest name its values.
func JoinKey(key, name string) string {
	if key == "" {
		return name
	}
	return key + "." + name
}

// atomicKey holds one value even when it is written as a map: a path or
// { git: <url> } replaces the whole value of the file before.
const atomicKey = "source"

// loader merges the files of a project and remembers where every value
// comes from.
type loader struct {
	file    string // the file being merged
	origins map[string]Origin
}

// overlay lays src over dst: two maps merge by key, anything else is
// replaced by src.
func (l *loader) overlay(dst, src *yaml.Node, key string) *yaml.Node {
	src = deref(src)
	if dst != nil {
		dst = deref(dst)
	}
	if dst == nil || dst.Kind != yaml.MappingNode ||
		src.Kind != yaml.MappingNode || key == atomicKey {
		l.forget(key)
		l.record(src, key)
		return src
	}
	out := *dst
	out.Content = slices.Clone(dst.Content)
	for i := 0; i+1 < len(src.Content); i += 2 {
		k, v := src.Content[i], src.Content[i+1]
		sub := JoinKey(key, k.Value)
		if j := keyIndex(&out, k.Value); j >= 0 {
			out.Content[j+1] = l.overlay(out.Content[j+1], v, sub)
			continue
		}
		out.Content = append(out.Content, k, l.overlay(nil, v, sub))
	}
	return &out
}

// keyIndex returns the index of the key name in the map n, or -1.
func keyIndex(n *yaml.Node, name string) int {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == name {
			return i
		}
	}
	return -1
}

// record remembers the file of every value under key.
func (l *loader) record(n *yaml.Node, key string) {
	n = deref(n)
	if n.Kind == yaml.MappingNode && key != atomicKey {
		for i := 0; i+1 < len(n.Content); i += 2 {
			l.record(n.Content[i+1], JoinKey(key, n.Content[i].Value))
		}
		return
	}
	l.origins[key] = Origin{File: l.file, Line: n.Line}
}

// forget drops the origins of key and of everything under it.
func (l *loader) forget(key string) {
	for k := range l.origins {
		if k == key || key == "" || strings.HasPrefix(k, key+".") ||
			strings.HasPrefix(k, key+"[") {
			delete(l.origins, k)
		}
	}
}

// checker compares the nodes of one file with the types of the manifest:
// unknown keys, duplicate keys and values of the wrong kind.
type checker struct {
	file string // as shown in messages
	errs []error
}

func (c *checker) fail(n *yaml.Node, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	c.errs = append(c.errs, fmt.Errorf("%s:%d: %s", c.file, n.Line, msg))
}

func (c *checker) check(n *yaml.Node, t reflect.Type, key string) {
	n = deref(n)
	if n.Tag == "!!null" {
		return
	}
	if t == reflect.TypeFor[Source]() && n.Kind != yaml.MappingNode {
		if n.Kind != yaml.ScalarNode {
			c.fail(n, "%s: want a path or { git: <url> }", key)
		}
		return
	}
	switch t.Kind() {
	case reflect.Pointer:
		c.check(n, t.Elem(), key)
	case reflect.Struct:
		if n.Kind != yaml.MappingNode {
			c.fail(n, "%s: want keys and values", key)
			return
		}
		fields := yamlFields(t)
		c.eachKey(n, key, func(k, v *yaml.Node, sub string) {
			ft, ok := fields[k.Value]
			if !ok {
				c.fail(k, "unknown key %q", sub)
				return
			}
			c.check(v, ft, sub)
		})
	case reflect.Map:
		if n.Kind != yaml.MappingNode {
			c.fail(n, "%s: want keys and values", key)
			return
		}
		c.eachKey(n, key, func(_, v *yaml.Node, sub string) {
			c.check(v, t.Elem(), sub)
		})
	case reflect.Slice:
		if n.Kind != yaml.SequenceNode {
			c.fail(n, "%s: want a list", key)
			return
		}
		for i, v := range n.Content {
			c.check(v, t.Elem(), fmt.Sprintf("%s[%d]", key, i))
		}
	case reflect.String:
		if n.Kind != yaml.ScalarNode {
			c.fail(n, "%s: want a single value", key)
		}
	case reflect.Int:
		if n.Kind != yaml.ScalarNode || n.Tag != "!!int" {
			c.fail(n, "%s: want a number, got %s", key, show(n))
		}
	case reflect.Bool:
		if n.Kind != yaml.ScalarNode || n.Tag != "!!bool" {
			c.fail(n, "%s: want true or false, got %s", key, show(n))
		}
	}
}

// eachKey calls fn for every key of the map n and reports duplicate keys.
func (c *checker) eachKey(n *yaml.Node, key string,
	fn func(k, v *yaml.Node, sub string)) {
	seen := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		sub := JoinKey(key, k.Value)
		if seen[k.Value] {
			c.fail(k, "duplicate key %q", sub)
			continue
		}
		seen[k.Value] = true
		fn(k, v, sub)
	}
}

// show quotes a scalar for a message and names other kinds of nodes.
func show(n *yaml.Node) string {
	switch n.Kind {
	case yaml.MappingNode:
		return "keys and values"
	case yaml.SequenceNode:
		return "a list"
	}
	return strconv.Quote(n.Value)
}

// yamlFields maps the yaml names of the fields of the struct t to their
// types.
func yamlFields(t reflect.Type) map[string]reflect.Type {
	fields := map[string]reflect.Type{}
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if !f.IsExported() || name == "" || name == "-" {
			continue
		}
		fields[name] = f.Type
	}
	return fields
}

func (m *Manifest) setDefaults() {
	if m.Dir == "" {
		m.Dir = DefaultDir
	}
	if m.Report == "" {
		m.Report = DefaultReport
	}
	if m.Stend.Service == "" {
		m.Stend.Service = DefaultStendService
	}
	if m.Stend.Port == 0 {
		m.Stend.Port = DefaultStendPort
	}
	if m.Coverage != nil && m.Coverage.Dir == "" {
		m.Coverage.Dir = DefaultCoverDir
	}
	// null in local.yaml takes a need away
	maps.DeleteFunc(m.Needs, func(_, dir string) bool { return dir == "" })
}

var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// CheckProjectName checks a project name, which is a part of the compose
// project of its stands: lowercase letters, digits and hyphens, and no
// hyphen first. The names of the copies of a stand follow it too.
func CheckProjectName(name string) error {
	if !projectName.MatchString(name) {
		return fmt.Errorf("%q: use lowercase letters, digits and hyphens, "+
			"and start with a letter or a digit", name)
	}
	return nil
}

// validate checks the values that have no sensible default.
func (m *Manifest) validate() error {
	var errs []error
	if m.Project == "" {
		errs = append(errs, m.Problem("project", "required"))
	} else if err := CheckProjectName(m.Project); err != nil {
		errs = append(errs, m.Problem("project", "%v", err))
	}
	if m.App.Service == "" {
		errs = append(errs, m.Problem("app.service", "required"))
	}
	if m.App.Port == 0 {
		errs = append(errs, m.Problem("app.port", "required"))
	} else if err := m.checkPort("app.port", m.App.Port); err != nil {
		errs = append(errs, err)
	}
	if err := m.checkPort("stend.port", m.Stend.Port); err != nil {
		errs = append(errs, err)
	}
	if p := m.Parallel; p != nil && (*p < 1 || *p > MaxParallel) {
		errs = append(errs, m.Problem("parallel",
			"%d: want a number of copies from 1 to %d", *p, MaxParallel))
	}
	if m.App.Service != "" && m.Stend.Service == m.App.Service {
		errs = append(errs, m.Problem("stend.service",
			"%q is also app.service: the sidecar needs a service of its own",
			m.Stend.Service))
	}
	for _, name := range slices.Sorted(maps.Keys(m.Needs)) {
		// a part of a host name: <service>.<name>
		if err := CheckProjectName(name); err != nil {
			errs = append(errs, m.Problem("needs."+name, "%v", err))
		}
	}
	for i, s := range m.Reset.Remigrate {
		key := fmt.Sprintf("reset.remigrate[%d]", i)
		if s.Service == "" {
			errs = append(errs, m.Problem(key+".service", "required"))
		}
		if s.Run == "" {
			errs = append(errs, m.Problem(key+".run", "required"))
		}
	}
	return errors.Join(errs...)
}

func (m *Manifest) checkPort(key string, port int) error {
	if port < 1 || port > 65535 {
		return m.Problem(key, "%d: want a port from 1 to 65535", port)
	}
	return nil
}

// Problem reports a bad value of key with the file and line it comes from.
// A value that is missing belongs in stend.yaml.
func (m *Manifest) Problem(key, format string, args ...any) error {
	o := m.Origin(key)
	loc := m.Paths.Rel(m.Paths.Manifest())
	if o.File != "" {
		loc = m.Paths.Rel(o.File)
	}
	if o.Line > 0 {
		loc += ":" + strconv.Itoa(o.Line)
	}
	return fmt.Errorf("%s: %s: %s", loc, key, fmt.Sprintf(format, args...))
}
