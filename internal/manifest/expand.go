package manifest

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// Env is what ${VAR} in the manifest expands from: the process
// environment, then the env files of the manifest.
type Env struct {
	environ func(string) (string, bool)
	vars    map[string]string // of the env files, a later line over an earlier one
}

// Lookup returns the value of a variable: from the process environment,
// else from the env files.
func (e *Env) Lookup(name string) (string, bool) {
	if v, ok := e.environ(name); ok {
		return v, true
	}
	v, ok := e.vars[name]
	return v, ok
}

// FileVars returns the variables of the env files alone, a later file over
// an earlier one. The commands stend runs get them, under the variables of
// the process environment.
func (e *Env) FileVars() map[string]string {
	return maps.Clone(e.vars)
}

// notExpanded are keys whose values are left as written. Commands are run
// by a shell, which expands their variables itself: build.run sees
// STEND_COVER_FLAGS, which stend sets for the build, and those of reset run
// in a container with the environment of its service. env_files expand before
// the env files are read, from the process environment only.
var notExpanded = map[string]bool{
	"env_files":           true,
	"build.run":           true,
	"reset.remigrate.run": true,
	"reset.seed.run":      true,
}

// Expand reads the env files of the manifest and replaces ${NAME} and
// ${NAME:-default} in its values, from the process environment, then the env
// files; a later env file wins over an earlier one. The env files are paths
// relative to the project and expand from the process environment only.
// environ looks up the process environment: os.LookupEnv. All problems are
// reported at once, each with its file and key.
//
// Call it once, after Load: $$ becomes $, so a second call would expand
// what the first one left. After an error the manifest is half expanded.
func (m *Manifest) Expand(environ func(string) (string, bool)) (*Env, error) {
	e := &Env{environ: environ, vars: map[string]string{}}
	var errs []error
	for i, f := range m.EnvFiles {
		key := fmt.Sprintf("env_files[%d]", i)
		f, err := expand(f, environ)
		if err != nil {
			errs = append(errs, m.Problem(key, "%v", err))
			continue
		}
		m.EnvFiles[i] = f
		data, err := os.ReadFile(m.Path(f))
		if errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, m.Problem(key, "%s: no such file", f))
			continue
		}
		if err != nil {
			errs = append(errs, m.Problem(key, "%v", err))
			continue
		}
		if err := e.parse(string(data)); err != nil {
			errs = append(errs, fmt.Errorf("%s:%w", m.Paths.Rel(m.Path(f)), err))
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	x := expander{m: m, env: e}
	x.walk(reflect.ValueOf(m).Elem(), "")
	if len(x.errs) > 0 {
		return nil, errors.Join(x.errs...)
	}
	// checks of values that may hold ${VAR}
	if c := m.Coverage; c != nil && !path.IsAbs(c.Dir) {
		errs = append(errs, m.Problem("coverage.dir",
			"%q: want an absolute path in the application's container", c.Dir))
	}
	errs = append(errs, m.checkReport())
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return e, nil
}

// checkReport refuses a report directory that holds the project: every
// report replaces the entries of the directory with its own, so it must
// not be the project directory or one above it, nor hold dir, the tests,
// or the state of the stands.
func (m *Manifest) checkReport() error {
	report := m.Path(m.Report)
	for _, p := range []struct{ dir, what string }{
		{m.Paths.Root, "the project"},
		{m.Path(m.Dir), "dir, the tests"},
		{m.Paths.Envs(), "the state of the stands"},
	} {
		if holds(report, p.dir) {
			return m.Problem("report", "%q holds %s: every report replaces "+
				"what it finds there; name a directory of its own, such as %s",
				m.Report, p.what, DefaultReport)
		}
	}
	return nil
}

// holds tells whether the directory dir is p or a directory above it.
func holds(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && filepath.IsLocal(rel)
}

// expander replaces ${VAR} in the string values of a manifest.
type expander struct {
	m    *Manifest
	env  *Env
	errs []error
}

var listIndex = regexp.MustCompile(`\[\d+\]`)

func (x *expander) walk(v reflect.Value, key string) {
	if notExpanded[listIndex.ReplaceAllString(key, "")] {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			x.walk(v.Elem(), key)
		}
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[Source]() {
			x.walk(v.FieldByName("Path"), key)
			x.walk(v.FieldByName("Git"), JoinKey(key, "git"))
			return
		}
		for f, fv := range v.Fields() {
			if name, ok := yamlName(f); ok {
				x.walk(fv, JoinKey(key, name))
			}
		}
	case reflect.Map:
		keys := v.MapKeys()
		slices.SortFunc(keys, func(a, b reflect.Value) int {
			return strings.Compare(a.String(), b.String())
		})
		for _, k := range keys {
			s, ok := x.expand(v.MapIndex(k).String(), JoinKey(key, k.String()))
			if ok {
				v.SetMapIndex(k, reflect.ValueOf(s))
			}
		}
	case reflect.Slice:
		for i := range v.Len() {
			x.walk(v.Index(i), fmt.Sprintf("%s[%d]", key, i))
		}
	case reflect.String:
		if s, ok := x.expand(v.String(), key); ok {
			v.SetString(s)
		}
	}
}

func (x *expander) expand(s, key string) (string, bool) {
	s, err := expand(s, x.env.Lookup)
	if err != nil {
		x.errs = append(x.errs, x.m.Problem(key, "%v", err))
		return "", false
	}
	return s, true
}

// CheckVars reports a variable in s that a value of the manifest cannot
// hold: only ${NAME} and ${NAME:-default} are expanded.
func CheckVars(s string) error {
	_, err := expand(s, func(string) (string, bool) { return "", true })
	return err
}

var varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// expand replaces ${NAME} and ${NAME:-default} in s with values of lookup.
// The default is taken when the variable is unset or empty, and may hold
// variables too; an unset variable without a default is an error. $$ is a $;
// any other $ is kept as written.
func expand(s string, lookup func(string) (string, bool)) (string, error) {
	if !strings.Contains(s, "$") {
		return s, nil
	}
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '$')
		if i < 0 {
			b.WriteString(s)
			return b.String(), nil
		}
		b.WriteString(s[:i])
		s = s[i:]
		switch {
		case strings.HasPrefix(s, "$$"):
			b.WriteByte('$')
			s = s[2:]
		case strings.HasPrefix(s, "${"):
			end := closingBrace(s)
			if end < 0 {
				return "", fmt.Errorf("%s: no closing }", s)
			}
			v, err := variable(s[2:end], lookup)
			if err != nil {
				return "", err
			}
			b.WriteString(v)
			s = s[end+1:]
		default:
			b.WriteByte('$')
			s = s[1:]
		}
	}
}

// closingBrace returns the index of the } that closes the ${ at the start
// of s, or -1.
func closingBrace(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch {
		case strings.HasPrefix(s[i:], "$$"):
			i++
		case strings.HasPrefix(s[i:], "${"):
			depth++
			i++
		case s[i] == '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// variable returns the value of NAME or NAME:-default, the text between
// ${ and }.
func variable(expr string, lookup func(string) (string, bool)) (string, error) {
	name, def, hasDef := strings.Cut(expr, ":-")
	if !varName.MatchString(name) {
		return "", fmt.Errorf("${%s}: want ${NAME} or ${NAME:-default}", expr)
	}
	v, ok := lookup(name)
	switch {
	case hasDef && v == "":
		return expand(def, lookup)
	case !ok:
		return "", fmt.Errorf("${%s} is not set and has no default", name)
	}
	return v, nil
}

var envKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)

// parse reads an env file into e.vars without running a shell: values may
// hold spaces, quotes and &&. The syntax is that of compose:
//
//	# a comment
//	KEY=value with spaces    # a comment after a space
//	export KEY=value
//	KEY='literal: no ${VAR}, no escapes'
//	KEY="escapes \n \t \" \\ \$, ${VAR}, and lines
//	that go on"
//
// ${VAR} in unquoted and double-quoted values expands from the process
// environment, then the lines above and the env files before. A later line
// wins. Errors start with the line number.
func (e *Env) parse(src string) error {
	src = strings.TrimPrefix(src, "\uFEFF")
	src = strings.ReplaceAll(src, "\r\n", "\n")
	line := 0
	next := func() (string, bool) {
		if src == "" {
			return "", false
		}
		text, rest, _ := strings.Cut(src, "\n")
		src = rest
		line++
		return text, true
	}
	for {
		text, ok := next()
		if !ok {
			return nil
		}
		start := line
		s := strings.TrimLeft(text, " \t")
		if s == "" || s[0] == '#' {
			continue
		}
		if rest, ok := strings.CutPrefix(s, "export"); ok &&
			(strings.HasPrefix(rest, " ") || strings.HasPrefix(rest, "\t")) {
			s = strings.TrimLeft(rest, " \t")
		}
		key, val, ok := strings.Cut(s, "=")
		key = strings.TrimSpace(key)
		if !ok || !envKey.MatchString(key) {
			return fmt.Errorf("%d: want KEY=value", start)
		}
		v, err := e.value(val, next)
		if err != nil {
			return fmt.Errorf("%d: %s: %w", start, key, err)
		}
		e.vars[key] = v
	}
}

// value reads the value of a line of an env file from s, the text after
// KEY=; next returns the lines after it, for a value in quotes that goes on.
func (e *Env) value(s string, next func() (string, bool)) (string, error) {
	val := strings.TrimLeft(s, " \t")
	if val == "" || val[0] != '"' && val[0] != '\'' {
		return expand(strings.TrimSpace(cutComment(s)), e.Lookup)
	}
	q := val[0]
	val, err := quoted(val[1:], q, next)
	if err != nil || q == '\'' {
		return val, err
	}
	return expand(unescape(val), e.Lookup)
}

// quoted returns s, the text after an opening quote q, up to the closing
// one, which may be on one of the lines of next.
func quoted(s string, q byte, next func() (string, bool)) (string, error) {
	for {
		if end := closingQuote(s, q); end >= 0 {
			tail := strings.TrimSpace(s[end+1:])
			if tail != "" && tail[0] != '#' {
				return "", fmt.Errorf("text after the closing %c", q)
			}
			return s[:end], nil
		}
		line, ok := next()
		if !ok {
			return "", fmt.Errorf("no closing %c", q)
		}
		s += "\n" + line
	}
}

// closingQuote returns the index of the quote q that ends s, or -1. In
// double quotes a backslash escapes the next character.
func closingQuote(s string, q byte) int {
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && q == '"':
			i++
		case s[i] == q:
			return i
		}
	}
	return -1
}

// cutComment drops a comment from an unquoted value: a # after a space,
// also the space after =.
func cutComment(s string) string {
	for i := 1; i < len(s); i++ {
		if s[i] == '#' && (s[i-1] == ' ' || s[i-1] == '\t') {
			return s[:i]
		}
	}
	return s
}

// unescape resolves the escapes of a double-quoted value. \$ becomes $$,
// which expand turns into a $ that starts no variable.
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case '\\', '"':
			b.WriteByte(s[i])
		case '$':
			b.WriteString("$$")
		default:
			b.WriteByte('\\')
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
