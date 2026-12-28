package cli

// stend check and stend config, about the project of the working directory:
// what would stop its stand, and the values of its manifest with the files
// they come from.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/manifest"
)

// checkCommand is `stend check`.
type checkCommand struct {
	Source string `long:"source" value-name:"DIR" description:"directory of the application's sources, over the manifest and ~/.stend/config.yaml"`
}

// configCommand is `stend config`.
type configCommand struct{}

func (c *checkCommand) Execute(args []string) error {
	if err := noMore("check", args); err != nil {
		return err
	}
	return runStands(c.run)
}

func (c *configCommand) Execute(args []string) error {
	if err := noMore("config", args); err != nil {
		return err
	}
	return runStands(c.run)
}

// check is the result of one check of stend check.
type check struct {
	name string
	// found is what the check found, when it passed.
	found string
	// skipped tells why the check did not run.
	skipped  string
	problems []error
}

// run checks the project of the working directory: its manifest, Docker and
// compose, the sources and the services the manifest names. It prints the
// result of every check with all the problems it found; any problem is an
// error.
func (c *checkCommand) run(ctx context.Context, s *stands) error {
	paths, err := manifest.Find(s.dir)
	if err != nil {
		return withInitHint(err)
	}
	k := &checker{s: s, paths: paths, sourceFlag: c.Source}
	checks := []check{k.manifest(), k.docker(ctx), k.sources(), k.services(ctx)}
	switch n := printChecks(s.stdout, checks); n {
	case 0:
		return nil
	case 1:
		return errors.New("stend check found 1 problem")
	default:
		return fmt.Errorf("stend check found %d problems", n)
	}
}

// checker runs the checks of stend check in order: a check uses what the
// ones before it found.
type checker struct {
	s     *stands
	paths manifest.Paths
	// sourceFlag is --source, "" without it.
	sourceFlag string

	m    *manifest.Manifest // nil when the manifest has problems
	vars *manifest.Env
	// compose tells whether docker compose runs, recent enough.
	compose bool
	source  string // the directory of the sources, when found
}

// needsManifest is why a check that needs the manifest did not run.
const needsManifest = "needs a manifest without problems"

// manifest loads the manifest and expands its variables, as up does.
func (k *checker) manifest() check {
	r := check{name: "manifest"}
	m, vars, err := k.s.Load(k.paths)
	if err != nil {
		r.problems = problems(err)
		return r
	}
	k.m, k.vars = m, vars
	var files []string
	if k.paths.Workspace != "" {
		files = append(files, k.paths.Workspace)
	}
	files = append(files, k.paths.Manifest())
	if hurl.FileExists(k.paths.Local()) {
		files = append(files, k.paths.Local())
	}
	for _, f := range m.EnvFiles {
		files = append(files, m.Path(f))
	}
	for i, f := range files {
		files[i] = m.Paths.Rel(f)
	}
	r.found = fmt.Sprintf("%s in %s, from %s", m.Project, m.Paths.Root,
		strings.Join(files, ", "))
	return r
}

// docker checks that the Docker daemon answers and that compose is recent
// enough. Neither needs the manifest.
func (k *checker) docker(ctx context.Context) check {
	r := check{name: "docker"}
	c := &compose.Command{Environ: k.s.Environ, Runner: k.s.runner}
	server, err := c.ServerVersion(ctx)
	if errors.Is(err, compose.ErrNoDocker) {
		r.problems = []error{compose.ErrNoDocker}
		return r
	}
	if err != nil {
		r.problems = append(r.problems, err)
	}
	v, err := c.CheckVersion(ctx)
	if err != nil {
		r.problems = append(r.problems, err)
	} else {
		k.compose = true
	}
	if len(r.problems) == 0 {
		r.found = "Docker " + server + ", compose " + v
	}
	return r
}

// sources finds the directory of the application's sources, as up does:
// a project that names none and has no build.run needs none.
func (k *checker) sources() check {
	r := check{name: "sources"}
	if k.m == nil {
		r.skipped = needsManifest
		return r
	}
	dir, err := k.s.Source(k.m, k.vars, k.sourceFlag)
	switch {
	case err != nil:
		r.problems = problems(err)
	case dir == "":
		r.found = "none needed: the manifest names none and has no build.run"
	default:
		k.source, r.found = dir, dir
	}
	return r
}

// services reads the compose files of the default stand and checks the
// services the manifest names in them (see compose.Check).
func (k *checker) services(ctx context.Context) check {
	r := check{name: "services"}
	switch {
	case k.m == nil:
		r.skipped = needsManifest
		return r
	case !k.compose:
		r.skipped = "needs docker compose"
		return r
	}
	env := k.s.Env(k.m, k.vars, "")
	env.Source = k.source
	c, err := compose.New(env, k.s.runner)
	if err != nil {
		r.problems = problems(err)
		return r
	}
	cfg, err := c.Config(ctx)
	if err == nil {
		err = compose.Check(env, cfg, k.s.version)
	}
	if err != nil {
		r.problems = problems(err)
		return r
	}
	m := k.m
	sidecar := "of the compose files"
	if _, ok := cfg.Services[m.Stend.Service]; !ok {
		// Check has refused a manifest whose sidecar has no image
		image, _ := compose.SidecarImage(m, k.s.version)
		sidecar = "generated, " + image
	}
	r.found = fmt.Sprintf("application %s, sidecar %s (%s)", m.App.Service,
		m.Stend.Service, sidecar)
	return r
}

// problems returns the problems err holds: each error errors.Join joined
// on its own.
func problems(err error) []error {
	j, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return []error{err}
	}
	var all []error
	for _, e := range j.Unwrap() {
		all = append(all, problems(e)...)
	}
	return all
}

// printChecks prints a line for every check, with the problems of the
// checks that failed below it, and returns how many problems there are.
func printChecks(w io.Writer, checks []check) int {
	n := 0
	for _, c := range checks {
		status, text := "ok", c.found
		switch {
		case len(c.problems) == 1:
			status, text = "FAIL", "1 problem"
		case len(c.problems) > 1:
			status, text = "FAIL", fmt.Sprintf("%d problems", len(c.problems))
		case c.skipped != "":
			status, text = "skip", c.skipped
		}
		line := fmt.Sprintf("%-8s  %-4s  %s", c.name, status, text)
		_, _ = fmt.Fprintln(w, strings.TrimRight(line, " "))
		for _, p := range c.problems {
			msg := strings.ReplaceAll(strings.TrimSpace(p.Error()), "\n",
				"\n    ")
			_, _ = fmt.Fprintf(w, "  - %s\n", msg)
		}
		n += len(c.problems)
	}
	return n
}

// run prints the values of the manifest of the project, its variables
// expanded, each with the file and line it comes from (see configRows).
func (c *configCommand) run(_ context.Context, s *stands) error {
	m, _, err := s.project()
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(s.stdout, 0, 0, 2, ' ', 0)
	for _, r := range configRows(m) {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", r.origin, r.key, r.value)
	}
	return tw.Flush()
}

// configRow is a value of the manifest as stend config shows it.
type configRow struct {
	// origin is the file and line of the value, relative to the project
	// directory; "default" for a value stend sets.
	origin string
	key    string // as in the files: stend.postgres.DB_HOST
	value  string
}

// secretKey matches the names of map keys whose values are hidden:
// passwords, secrets, tokens, keys, credentials and connection strings, such
// as DB_PASS of stend.postgres and DATABASE_DSN.
var secretKey = regexp.MustCompile(`(?i)pass|secret|token|key|auth|cred|dsn`)

// urlPassword matches the password of a URL, user:password@, in any value:
// a database URL or a git URL with a token. A password may hold an @ that is
// not escaped: it ends at the last one before a slash.
var urlPassword = regexp.MustCompile(
	`([a-zA-Z][a-zA-Z0-9+.-]*://[^/:@\s]*):[^/\s]*@`)

// urlUser matches the user of an http(s) URL without a password, user@:
// git takes a token there too, as in https://<token>@github.com/. The user
// of an ssh URL, as git@, stays.
var urlUser = regexp.MustCompile(`(?i)(https?://)[^/:@\s]+@`)

// plainPassword matches the password of a connection string without a
// scheme, as user:password@tcp(db:3306)/shop of MySQL. The user is a word of
// its own, so git@host:path and the rest of a URL do not match; the password
// ends at the last @ of the word.
var plainPassword = regexp.MustCompile(
	`(^|[\s"'=,;])([^\s"'=,;:/@()]+):([^\s/][^\s]*|/[^\s/][^\s]*)@`)

// imageDigest starts what follows the @ of an image pinned by its digest,
// name:tag@sha256:..., which plainPassword matches too.
const imageDigest = "sha256:"

// namedPassword matches password=value inside a value, with the names that
// end in one, as sslpassword and --db-password: a connection string of
// PostgreSQL, the query of a URL, the environment or a flag of a command.
var namedPassword = regexp.MustCompile(
	`(?i)((?:password|passwd|passphrase|pass|pwd|secret|token)\s*=\s*)` +
		`('(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*"|[^\s;&'"]+)`)

// hidden stands for the value of a secret.
const hidden = "(hidden)"

// configRows returns the values of m in the order of its keys: those a file
// writes, also when empty, and those stend sets by default. A list gives a
// row for each item, a map one for each key in order. Values of map keys
// that secretKey matches are hidden, and so are the passwords in the other
// values (see hidePasswords).
func configRows(m *manifest.Manifest) []configRow {
	w := &configWalk{m: m}
	w.walk(reflect.ValueOf(m).Elem(), "", false, false)
	return w.rows
}

// configWalk collects the rows of a manifest.
type configWalk struct {
	m    *manifest.Manifest
	rows []configRow
}

// walk adds the rows of the value v of key. whole is true inside a value
// that the files replace as a whole, a list or source: its parts have the
// origin of the whole. secret hides v.
func (w *configWalk) walk(v reflect.Value, key string, whole, secret bool) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			w.walk(v.Elem(), key, whole, false)
		}
	case reflect.Struct:
		if src, ok := v.Interface().(manifest.Source); ok {
			if src.Git != "" {
				w.walk(reflect.ValueOf(src.Git), key+".git", true, false)
			} else {
				w.walk(reflect.ValueOf(src.Path), key, true, false)
			}
			return
		}
		t := v.Type()
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
			if f.IsExported() && name != "" && name != "-" {
				w.walk(v.Field(i), manifest.JoinKey(key, name), whole, false)
			}
		}
	case reflect.Map:
		keys := v.MapKeys()
		slices.SortFunc(keys, func(a, b reflect.Value) int {
			return strings.Compare(a.String(), b.String())
		})
		for _, k := range keys {
			w.walk(v.MapIndex(k), key+"."+k.String(), whole,
				secretKey.MatchString(k.String()))
		}
	case reflect.Slice:
		for i := range v.Len() {
			w.walk(v.Index(i), fmt.Sprintf("%s[%d]", key, i), true, false)
		}
	default:
		o, written := w.m.OwnOrigin(key)
		if whole {
			// a part of a list or of source has the origin of the whole,
			// written or not: only those with a value are shown
			o, written = w.m.Origin(key), false
		}
		if v.IsZero() && !written {
			return
		}
		w.rows = append(w.rows, configRow{
			origin: originText(w.m, o), key: key, value: configValue(v, secret),
		})
	}
}

// originText shows where a value of m comes from: file:line, relative to the
// project directory, or "default".
func originText(m *manifest.Manifest, o manifest.Origin) string {
	if o.File == "" {
		return "default"
	}
	return m.Paths.Rel(o.File) + ":" + strconv.Itoa(o.Line)
}

// configValue shows a value: a string as it is, unless it is empty, starts
// or ends with a space or holds characters a terminal would not show as
// they are, which are quoted; a secret that is not empty as hidden, and the
// passwords in any string too (see hidePasswords).
func configValue(v reflect.Value, secret bool) string {
	switch v.Kind() {
	case reflect.String:
		s := hidePasswords(v.String())
		switch {
		case secret && s != "":
			return hidden
		case s == "" || strings.TrimSpace(s) != s ||
			strconv.Quote(s) != `"`+s+`"`:
			return strconv.Quote(s)
		}
		return s
	case reflect.Int:
		return strconv.FormatInt(v.Int(), 10)
	case reflect.Bool:
		return strconv.FormatBool(v.Bool())
	}
	return fmt.Sprint(v.Interface())
}

// hidePasswords returns s with the passwords it holds hidden: of a URL, of a
// connection string and of a name=value, and the user of an http(s) URL,
// which may be a token.
func hidePasswords(s string) string {
	s = urlPassword.ReplaceAllString(s, "$1:"+hidden+"@")
	s = urlUser.ReplaceAllString(s, "${1}"+hidden+"@")
	s = hidePlainPasswords(s)
	return namedPassword.ReplaceAllString(s, "${1}"+hidden)
}

// hidePlainPasswords returns s with what plainPassword matches hidden, but the
// tag of an image pinned by its digest.
func hidePlainPasswords(s string) string {
	var b strings.Builder
	end := 0
	for _, m := range plainPassword.FindAllStringSubmatchIndex(s, -1) {
		if strings.HasPrefix(s[m[1]:], imageDigest) {
			continue
		}
		b.WriteString(s[end:m[6]])
		b.WriteString(hidden)
		end = m[7]
	}
	b.WriteString(s[end:])
	return b.String()
}
