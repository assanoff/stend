package scaffold

// What stend init finds out about the directory of a project: the
// directory of its tests, its sources, its compose files, the application,
// its port, and the database and broker of the sidecar.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/build"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/manifest"
)

// The files init writes, relative to the project directory.
const (
	manifestFile  = ".stend/stend.yaml"
	ignoreFile    = ".stend/.gitignore"
	composeFile   = ".stend/compose.yml"
	dockerFile    = ".stend/Dockerfile"
	dockerIgnore  = dockerFile + ".dockerignore"
	workspaceFile = ".stend/workspace.yaml"
)

const (
	// defaultDir holds the tests unless they are in the project directory
	// itself.
	defaultDir = "e2e"
	// defaultApp is the service of an application init adds itself.
	defaultApp = "app"
	// defaultPort is written for an application whose port init cannot
	// find; a TODO marks it.
	defaultPort = 8080
)

// project is what init found out about the project directory.
type project struct {
	root string
	name string
	// shared is set for tests in a repository of their own (--source):
	// the sources are elsewhere.
	shared bool
	// dir holds tests/, mocks/ and scenarios/, relative to root.
	dir string
	// smoke is set when tests/ of dir holds no hurl file.
	smoke bool
	// source is the path of the sources relative to root, and git their
	// repository; one of them is set.
	source, git string
	// sourceDir is the directory of the sources on this machine; empty
	// when it is not known.
	sourceDir string
	envFiles  []string
	// files are the compose files, relative to root, with slashes.
	files []string
	app   string
	port  int
	// generated is set when .stend/compose.yml adds the application: the
	// compose files do not describe it. dependsOn are the services it
	// waits for then.
	generated bool
	dependsOn []dependency
	// goPackage is the main package that build.run builds for a generated
	// application, "." or "./cmd/<name>", and goCmd the name of its binary,
	// which the image copies; empty when the Dockerfile of the sources
	// builds the image.
	goPackage, goCmd string
	// stend is the sidecar the compose files describe; empty when stend
	// generates it.
	stend     string
	stendPort int
	// postgres and rabbitmq are the keys of stend.postgres and
	// stend.rabbitmq.
	postgres, rabbitmq []keyValue
	// release is set when this stend has an image of its own.
	release bool
	todos   []todo
}

// dependency is a service the generated application waits for.
type dependency struct {
	service, condition string
}

type keyValue struct {
	key, value string
}

// todo is what init could not find out: a TODO comment at key of file and
// a line of what init prints.
type todo struct {
	file string // relative to the project
	// key is where the comment goes: a key of the manifest, or a place in
	// another file.
	key  string
	text string
}

func (p *project) todof(file, key, format string, args ...any) {
	p.todos = append(p.todos, todo{file: file, key: key,
		text: fmt.Sprintf(format, args...)})
}

// detect finds out what init writes for the project of o.
func detect(ctx context.Context, o Options) (*project, error) {
	p := &project{root: o.Root, shared: o.Source != ""}
	p.name = projectName(filepath.Base(o.Root))
	if p.name == "" {
		p.name = defaultApp
		p.todof(manifestFile, "project", "project: the name of the directory "+
			"makes no project name: use lowercase letters, digits and hyphens")
	}
	_, p.release = compose.ReleaseImage(o.Version)
	if err := p.findSource(o.Source); err != nil {
		return nil, err
	}
	if err := p.findDir(o.Dir); err != nil {
		return nil, err
	}
	if isFile(filepath.Join(p.root, ".env")) {
		p.envFiles = []string{".env"}
	}
	files := compose.DefaultFiles(p.root)
	if len(files) == 0 {
		p.app = cmp.Or(o.App, defaultApp)
		p.generate(true)
	} else {
		for _, f := range files {
			rel, err := filepath.Rel(p.root, f)
			if err != nil {
				return nil, err
			}
			p.files = append(p.files, filepath.ToSlash(rel))
		}
		cfg, raw, err := p.readConfig(ctx, o, files)
		if err != nil {
			return nil, err
		}
		if err := p.fromConfig(cfg, raw, o.App); err != nil {
			return nil, err
		}
	}
	if p.stend == "" && !p.release {
		p.todof(manifestFile, "stend.image", "stend.image: this stend is %s, "+
			"not a release, and has no image: set an image of stend", o.Version)
	}
	return p, nil
}

var notName = regexp.MustCompile(`[^a-z0-9]+`)

// projectName makes a project name of the name of a directory: lowercase
// letters, digits and hyphens. It is empty when nothing is left.
func projectName(base string) string {
	return strings.Trim(notName.ReplaceAllString(strings.ToLower(base), "-"),
		"-")
}

// gitURL matches the git URLs of --source: scheme://host/path and
// user@host:path.
var gitURL = regexp.MustCompile(`^([a-z][a-z0-9+.-]*://[^/]+/.+|[^@/:\s]+@[^:/\s]+:.+)$`)

// findSource reads --source: a directory, relative to the project
// directory (the working directory), or a git URL. Without it the sources
// are the project directory.
func (p *project) findSource(flag string) error {
	if flag == "" {
		p.source, p.sourceDir = ".", p.root
		return nil
	}
	dir := flag
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(p.root, dir)
	}
	if isDir(dir) {
		rel, err := filepath.Rel(p.root, dir)
		if err != nil {
			return err
		}
		p.source, p.sourceDir = filepath.ToSlash(rel), dir
		return nil
	}
	if gitURL.MatchString(flag) {
		p.git = flag
		return nil
	}
	return fmt.Errorf("--source %s: not a directory, nor a git URL such as "+
		"https://host/path/name.git or git@host:path/name.git", flag)
}

// findDir finds the directory of the tests: --dir; else . when tests/
// holds hurl files or the sources are elsewhere; else e2e, unless e2e/
// belongs to another tool.
func (p *project) findDir(flag string) error {
	switch {
	case flag != "":
		dir, err := inside(p.root, flag)
		if err != nil {
			return fmt.Errorf("--dir %s: %w", flag, err)
		}
		p.dir = dir
	case hasHurl(filepath.Join(p.root, "tests")) || p.shared:
		p.dir = "."
	default:
		p.dir = defaultDir
		e2e := filepath.Join(p.root, defaultDir)
		_, err := os.Lstat(e2e)
		if err == nil && !isDir(filepath.Join(e2e, "tests")) {
			return fmt.Errorf("%s/ is here and has no tests/, so it belongs "+
				"to another tool: name the directory of the tests with --dir",
				defaultDir)
		}
	}
	p.smoke = !hasHurl(filepath.Join(p.root, p.dir, "tests"))
	return nil
}

// inside returns path relative to root, with slashes; it must not leave
// root.
func inside(root, path string) (string, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "", err
	}
	if !filepath.IsLocal(rel) {
		return "", errors.New("want a directory inside the project")
	}
	return filepath.ToSlash(rel), nil
}

// hasHurl tells whether dir or a directory below holds a hurl file.
func hasHurl(dir string) bool {
	found := false
	// What cannot be read holds none: the function returns no error, and so
	// WalkDir none either.
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".hurl") {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// rawEnv is the environment of each service as the compose files write it,
// before compose expands their variables.
type rawEnv map[string]map[string]string

// readConfig returns the compose files merged by docker compose, and the
// environment of their services as written: values that refer to
// variables are copied as written, so that a secret of .env does not go
// into the manifest.
func (p *project) readConfig(ctx context.Context, o Options, files []string) (*compose.Config, rawEnv, error) {
	c := &compose.Command{
		Project: p.name,
		Dir:     p.root,
		Files:   files,
		Environ: o.Environ,
		Runner:  o.Runner,
	}
	for _, f := range p.envFiles {
		c.EnvFiles = append(c.EnvFiles, filepath.Join(p.root, f))
	}
	if p.sourceDir != "" {
		c.Vars = map[string]string{environ.SourceVar: p.sourceDir}
	}
	cfg, err := c.Config(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read the compose files: %w", err)
	}
	out, err := c.Output(ctx, "config", "--no-interpolate", "--format", "json")
	if err != nil {
		return nil, nil, fmt.Errorf("read the compose files as written: %w",
			err)
	}
	raw, err := parseRawEnv(out)
	if err != nil {
		return nil, nil, fmt.Errorf("read the compose files as written: "+
			"docker compose config --no-interpolate: %w", err)
	}
	return cfg, raw, nil
}

// parseRawEnv reads the environment of the services from the result of
// docker compose config --no-interpolate, which keeps the map or the list
// the files write. A variable without a value, taken from the shell, is
// left out.
func parseRawEnv(data []byte) (rawEnv, error) {
	var doc struct {
		Services map[string]struct {
			Environment json.RawMessage `json:"environment"`
		} `json:"services"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	env := rawEnv{}
	for name, s := range doc.Services {
		vars := map[string]string{}
		var m map[string]json.RawMessage
		var l []string
		switch {
		case len(s.Environment) == 0: // the service sets none
		case json.Unmarshal(s.Environment, &m) == nil:
			for k, v := range m {
				var str string
				switch {
				case string(v) == "null": // no value: it is taken from the shell
				case json.Unmarshal(v, &str) == nil:
					vars[k] = str
				default: // a number or a boolean, as written
					vars[k] = string(v)
				}
			}
		case json.Unmarshal(s.Environment, &l) == nil:
			for _, kv := range l {
				if k, v, ok := strings.Cut(kv, "="); ok {
					vars[k] = v
				}
			}
		}
		env[name] = vars
	}
	return env, nil
}

// fromConfig finds the sidecar, the application, its port, the database
// and the broker in the compose files.
func (p *project) fromConfig(cfg *compose.Config, raw rawEnv, app string) error {
	names := slices.Sorted(maps.Keys(cfg.Services))
	p.findSidecar(cfg, names)
	if err := p.findApp(cfg, names, app); err != nil {
		return err
	}
	var deps map[string]compose.Dependency
	if !p.generated {
		sv := cfg.Services[p.app]
		deps = sv.DependsOn
		p.findPort(sv)
	}
	pg, pgOthers := p.pick(cfg, names, deps, "postgres")
	mq, mqOthers := p.pick(cfg, names, deps, "rabbitmq")
	if p.generated {
		for _, name := range []string{pg, mq} {
			if name == "" {
				continue
			}
			cond := "service_started"
			if hc := cfg.Services[name].Healthcheck; hc != nil && !hc.Disable {
				cond = "service_healthy"
			}
			p.dependsOn = append(p.dependsOn, dependency{name, cond})
		}
	}
	if p.stend != "" {
		return nil // a described sidecar reads none of its modules' keys
	}
	if len(pgOthers) > 0 {
		p.todof(manifestFile, "stend.postgres", "stend.postgres: %s are "+
			"PostgreSQL too: check that %s is the database of the application",
			strings.Join(pgOthers, ", "), pg)
	}
	if len(mqOthers) > 0 {
		p.todof(manifestFile, "stend.rabbitmq", "stend.rabbitmq: %s are "+
			"RabbitMQ too: check that %s is the broker of the application",
			strings.Join(mqOthers, ", "), mq)
	}
	if pg != "" {
		p.postgres = p.postgresKeys(serviceEnv{pg, cfg.Services[pg].Environment,
			raw[pg]})
	}
	if mq != "" {
		p.rabbitmq = p.rabbitmqKeys(serviceEnv{mq, cfg.Services[mq].Environment,
			raw[mq]})
	}
	return nil
}

// findSidecar finds a stend sidecar the compose files describe: the
// service stend, else the first service with an image of stend. It
// listens on STEND_PORT of its environment.
func (p *project) findSidecar(cfg *compose.Config, names []string) {
	name := manifest.DefaultStendService
	if _, ok := cfg.Services[name]; !ok {
		i := slices.IndexFunc(names, func(n string) bool {
			return imageName(cfg.Services[n].Image) == "stend"
		})
		if i < 0 {
			return
		}
		name = names[i]
	}
	sv := cfg.Services[name]
	p.stend, p.stendPort = name, manifest.DefaultStendPort
	port, err := strconv.Atoi(unescape(sv.Environment["STEND_PORT"]))
	if err == nil && port > 0 {
		p.stendPort = port
	}
	for _, pt := range sv.Ports {
		if pt.Target == p.stendPort {
			return
		}
	}
	p.todof(manifestFile, "stend.port", "stend.port: %s does not publish "+
		"port %d: add it to its ports in the compose files, stend reaches "+
		"the sidecar there", name, p.stendPort)
}

// findApp finds the service of the application: --app, else the only
// service with build. An --app the compose files do not have is added in
// .stend/compose.yml.
func (p *project) findApp(cfg *compose.Config, names []string, app string) error {
	if app != "" {
		if app == p.stend {
			return fmt.Errorf("--app %s: that is the stend sidecar", app)
		}
		p.app = app
		if _, ok := cfg.Services[app]; !ok {
			p.generate(false)
		}
		return nil
	}
	var built []string
	for _, n := range names {
		if cfg.Services[n].Build != nil && n != p.stend {
			built = append(built, n)
		}
	}
	switch len(built) {
	case 1:
		p.app = built[0]
		return nil
	case 0:
		return fmt.Errorf("no service of %s has build, so which one is "+
			"the application? Name it with --app; a name that is not among "+
			"%s adds the application in %s", strings.Join(p.files, ", "),
			strings.Join(names, ", "), composeFile)
	}
	return fmt.Errorf("%s all have build, so which one is the "+
		"application? Name it with --app", strings.Join(built, ", "))
}

// findPort finds the port of the application among its ports and those it
// exposes: the first TCP port.
func (p *project) findPort(sv compose.Service) {
	var ports []int
	add := func(port int) {
		if !slices.Contains(ports, port) {
			ports = append(ports, port)
		}
	}
	for _, pt := range sv.Ports {
		if pt.Protocol == "" || pt.Protocol == "tcp" {
			add(pt.Target)
		}
	}
	for _, e := range sv.Expose {
		if port, ok := exposed(e); ok {
			add(port)
		}
	}
	p.port = defaultPort
	switch len(ports) {
	case 0:
		p.todof(manifestFile, "app.port", "app.port: the compose files give "+
			"%s no port: write the port it listens on", p.app)
	case 1:
		p.port = ports[0]
	default:
		p.port = ports[0]
		shown := make([]string, len(ports))
		for i, port := range ports {
			shown[i] = strconv.Itoa(port)
		}
		p.todof(manifestFile, "app.port", "app.port: %s has the ports %s: "+
			"check that %d is the port of its HTTP API", p.app,
			strings.Join(shown, ", "), p.port)
	}
}

// exposed reads an entry of expose: 8080, 8080/tcp or 8000-8010. Other
// protocols than TCP are not ports of an HTTP API.
func exposed(e string) (int, bool) {
	port, proto, _ := strings.Cut(e, "/")
	if proto != "" && proto != "tcp" {
		return 0, false
	}
	port, _, _ = strings.Cut(port, "-")
	n, err := strconv.Atoi(port)
	return n, err == nil && n > 0
}

// pick returns the service whose image is image, preferring those the
// application depends on, and the other candidates.
func (p *project) pick(cfg *compose.Config, names []string, deps map[string]compose.Dependency, image string) (string, []string) {
	var all, used []string
	for _, n := range names {
		if n == p.app || n == p.stend || imageName(cfg.Services[n].Image) != image {
			continue
		}
		all = append(all, n)
		if _, ok := deps[n]; ok {
			used = append(used, n)
		}
	}
	if len(used) > 0 {
		all = used
	}
	if len(all) == 0 {
		return "", nil
	}
	return all[0], all[1:]
}

// imageName returns the name of an image without its registry, path, tag
// and digest: docker.io/library/postgres:16 is postgres.
func imageName(ref string) string {
	ref, _, _ = strings.Cut(ref, "@")
	if i := strings.LastIndexByte(ref, '/'); i >= 0 {
		ref = ref[i+1:]
	}
	name, _, _ := strings.Cut(ref, ":")
	return name
}

// postgresKeys returns stend.postgres for the PostgreSQL service e, from
// the variables of the official image: the user is postgres and the
// database is named after the user unless they say otherwise. DB_PORT is
// the module's default.
func (p *project) postgresKeys(e serviceEnv) []keyValue {
	keys := []keyValue{{"DB_HOST", e.name}}
	user, ok := p.value(e, "stend.postgres.DB_USER", "POSTGRES_USER")
	if !ok {
		user = "postgres"
	}
	keys = append(keys, keyValue{"DB_USER", user})
	pass, ok := p.value(e, "stend.postgres.DB_PASS", "POSTGRES_PASSWORD")
	if ok {
		keys = append(keys, keyValue{"DB_PASS", pass})
	} else if !p.hasTodo("stend.postgres.DB_PASS") {
		p.todof(manifestFile, "stend.postgres.DB_PASS",
			"stend.postgres.DB_PASS: %s sets no POSTGRES_PASSWORD: write the password of its database",
			e.name)
	}
	db, ok := p.value(e, "stend.postgres.DB_NAME", "POSTGRES_DB")
	if !ok {
		db = user
	}
	return append(keys, keyValue{"DB_NAME", db})
}

// rabbitmqKeys returns stend.rabbitmq for the RabbitMQ service e. The port,
// user and password are the module's defaults, those of the official
// image, unless the image is given another user.
func (p *project) rabbitmqKeys(e serviceEnv) []keyValue {
	keys := []keyValue{{"EVENTSOURCE_HOST", e.name}}
	user, ok := p.value(e, "stend.rabbitmq.EVENTSOURCE_USER", "RABBITMQ_DEFAULT_USER")
	if ok {
		keys = append(keys, keyValue{"EVENTSOURCE_USER", user})
	}
	pass, ok := p.value(e, "stend.rabbitmq.EVENTSOURCE_PASSWORD", "RABBITMQ_DEFAULT_PASS")
	if ok {
		keys = append(keys, keyValue{"EVENTSOURCE_PASSWORD", pass})
	}
	return keys
}

func (p *project) hasTodo(key string) bool {
	return slices.ContainsFunc(p.todos, func(t todo) bool {
		return t.key == key
	})
}

// serviceEnv is the environment of a service: as compose resolves it, $
// written as $$, and as the files write it (nil when unknown).
type serviceEnv struct {
	name          string
	resolved, raw map[string]string
}

// value returns the variable name of the service e as a value of the
// manifest key, and whether the service sets it. A value that refers to
// variables is kept as the files write it, so that a secret of an env file
// stays there: the manifest expands ${NAME} and ${NAME:-default} from the
// same env files. A form the manifest cannot read leaves a TODO.
func (p *project) value(e serviceEnv, key, name string) (string, bool) {
	r, ok := e.raw[name]
	if ok && strings.Contains(r, "$") && !bareVar(r) {
		if err := manifest.CheckVars(r); err != nil {
			p.todof(manifestFile, key, "%s: %s of %s is %s, and the manifest "+
				"reads only ${NAME} and ${NAME:-default}", key, name, e.name, r)
			return "", false
		}
		return r, true
	}
	v, ok := e.resolved[name]
	if !ok {
		return "", false
	}
	return literal(unescape(v)), true
}

// bareVar tells whether s refers to a variable as $NAME, which compose
// expands and the manifest does not.
func bareVar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '$' {
			continue
		}
		if i+1 < len(s) && s[i+1] == '$' {
			i++
			continue
		}
		if i+1 >= len(s) || s[i+1] != '{' {
			return true
		}
	}
	return false
}

// unescape turns a value of docker compose config, which writes $ as $$,
// into the value itself.
func unescape(s string) string {
	return strings.ReplaceAll(s, "$$", "$")
}

// literal writes s as a value of the manifest, which reads $$ as $.
func literal(s string) string {
	return strings.ReplaceAll(s, "$", "$$")
}

var cmdName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// goCommands returns the main packages of a Go module in dir, as go build
// takes them: "." for the root, then those of cmd/ by name. Without go.mod
// there are none.
func goCommands(dir string) []string {
	if !isFile(filepath.Join(dir, "go.mod")) {
		return nil
	}
	var pkgs []string
	if isMain(dir) {
		pkgs = append(pkgs, ".")
	}
	// no cmd/ is no command there
	entries, _ := os.ReadDir(filepath.Join(dir, "cmd"))
	for _, e := range entries {
		if e.IsDir() && cmdName.MatchString(e.Name()) &&
			isMain(filepath.Join(dir, "cmd", e.Name())) {
			pkgs = append(pkgs, "./cmd/"+e.Name())
		}
	}
	return pkgs
}

// isMain tells whether the Go files in dir are of a command as the stand
// builds it, for Linux without cgo: not a tool that a build tag keeps out.
func isMain(dir string) bool {
	target := build.Default
	target.GOOS, target.CgoEnabled = "linux", false
	// the package has its name also when a file of it has an error
	pkg, _ := target.ImportDir(dir, 0)
	return pkg.IsCommand()
}

// findCommand sets the command that build.run builds. Of several it takes the
// first and says so, unless the sources have a Dockerfile: that knows which
// one is the application.
func (p *project) findCommand(hasDockerfile bool) {
	pkgs := goCommands(p.root)
	if len(pkgs) == 0 || len(pkgs) > 1 && hasDockerfile {
		return
	}
	p.goPackage, p.goCmd = pkgs[0], p.app
	if name, ok := strings.CutPrefix(p.goPackage, "./cmd/"); ok {
		p.goCmd = name
	}
	if len(pkgs) > 1 {
		p.todof(manifestFile, "build.run", "build.run: check that %s is the "+
			"application: the module has also %s", p.goPackage,
			strings.Join(pkgs[1:], ", "))
	}
}

// generate adds the application in .stend/compose.yml: built on this
// machine by build.run for a Go module with a command, else from the
// Dockerfile of its sources. alone is set when the project has no compose
// files of its own.
func (p *project) generate(alone bool) {
	p.generated = true
	p.files = append(p.files, composeFile)
	p.port = defaultPort
	p.todof(manifestFile, "app.port", "app.port: the port %s listens on, "+
		"also in %s", p.app, composeFile)
	hasDockerfile := isFile(filepath.Join(p.sourceDir, "Dockerfile"))
	if !p.shared {
		p.findCommand(hasDockerfile)
	}
	if p.goCmd == "" && p.sourceDir != "" && !hasDockerfile {
		p.todof(composeFile, "build", "the sources have no Dockerfile: write "+
			"one, or give %s an image", p.app)
	}
	if alone {
		p.todof(composeFile, "services", "add the services %s needs, such as "+
			"its database", p.app)
	}
	p.todof(composeFile, "environment", "set the environment of %s, such as "+
		"the address of its database", p.app)
}
