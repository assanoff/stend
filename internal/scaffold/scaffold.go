// Package scaffold writes the .stend/ directory of a project for stend
// init: the manifest of its stand, found out from its compose files, and a
// smoke test when it has no tests. It never writes over a file.
package scaffold

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/manifest"
)

// Options are what stend init is told.
type Options struct {
	// Root is the directory to write .stend/ into, absolute: the working
	// directory.
	Root string
	// Dir is --dir: the directory of tests/, mocks/ and scenarios/,
	// relative to Root; empty finds it.
	Dir string
	// Source is --source: the sources of the application, a directory
	// relative to Root or a git URL, for tests in a repository of their
	// own; empty for tests in the application's repository.
	Source string
	// App is --app: the compose service of the application; empty finds
	// it.
	App string
	// Workspace writes .stend/workspace.yaml, for the root of a
	// repository of tests of many applications, and nothing else.
	Workspace bool
	// Version is the version of this stend: only a release has an image
	// of the sidecar.
	Version string
	// Environ is the environment of docker compose; nil is the environment
	// of this process.
	Environ []string
	// Runner runs docker compose; nil is compose.Exec.
	Runner compose.Runner
}

// Result is what Init wrote and what is left to the user.
type Result struct {
	// Written and Skipped are files relative to the root; a skipped file
	// was there already.
	Written, Skipped []string
	// Todo is what init could not find out, each marked TODO in a file
	// written: "<file>: <what>".
	Todo []string
	// Next is the command to run next.
	Next string
}

// Print shows the result: the files, what is left to fill in and what to
// run next.
func (r *Result) Print(w io.Writer) {
	var b strings.Builder
	for _, f := range r.Written {
		fmt.Fprintf(&b, "wrote %s\n", f)
	}
	for _, f := range r.Skipped {
		fmt.Fprintf(&b, "left %s as it is: it is there already\n", f)
	}
	if len(r.Todo) > 0 {
		b.WriteString("\nleft to fill in, marked TODO in the files:\n")
		for _, t := range r.Todo {
			fmt.Fprintf(&b, "  %s\n", t)
		}
	}
	if r.Next != "" {
		fmt.Fprintf(&b, "\nnext: %s\n", r.Next)
	}
	_, _ = io.WriteString(w, b.String())
}

// Init writes .stend/ of the project in o.Root, or with o.Workspace its
// workspace file. The result lists the files written, also when an error
// stops it half way.
func Init(ctx context.Context, o Options) (*Result, error) {
	if o.Workspace {
		return initWorkspace(o)
	}
	if err := noProject(o.Root); err != nil {
		return nil, err
	}
	if o.App != "" && !compose.IsServiceName(o.App) {
		return nil, fmt.Errorf("--app %q: want a service name of compose: "+
			"letters, digits, '.', '_' and '-', not starting with '-'", o.App)
	}
	p, err := detect(ctx, o)
	if err != nil {
		return nil, err
	}
	r := &Result{Next: "stend up, then stend suite"}
	err = write(o.Root, p.render(), r)
	// the TODOs of the files written, file by file
	for _, f := range r.Written {
		for _, t := range p.todos {
			if t.file == f {
				r.Todo = append(r.Todo, t.file+": "+t.text)
			}
		}
	}
	return r, err
}

// noProject checks that root is not a project yet, nor inside one.
func noProject(root string) error {
	paths, err := manifest.Find(root)
	switch {
	case errors.Is(err, manifest.ErrNotFound):
		return nil
	case err != nil:
		return err
	case paths.Root == root:
		return errors.New(manifestFile + " is there already: stend init " +
			"writes no file over it")
	}
	return fmt.Errorf("%s is inside the project %s: stend init writes no "+
		"project into another", root, paths.Root)
}

// initWorkspace writes .stend/workspace.yaml, the defaults of the projects
// below o.Root.
func initWorkspace(o Options) (*Result, error) {
	if o.Dir != "" || o.Source != "" || o.App != "" {
		return nil, errors.New("--workspace writes only " + workspaceFile +
			": --dir, --source and --app are for a project")
	}
	if _, err := os.Lstat(filepath.Join(o.Root, workspaceFile)); err == nil {
		return nil, errors.New(workspaceFile + " is there already: stend " +
			"init writes no file over it")
	}
	r := &Result{Next: "stend init --source <git URL of the application> " +
		"in a directory of each application"}
	return r, write(o.Root, []file{{workspaceFile, workspace(o.Version)}}, r)
}

// file is a file init writes, its path relative to the project.
type file struct {
	path string
	data string
}

// write writes files below root in their order, each only when it is not
// there yet, and records them in r.
func write(root string, files []file, r *Result) error {
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f.path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		w, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			r.Skipped = append(r.Skipped, f.path)
			continue
		}
		if err != nil {
			return err
		}
		_, err = io.WriteString(w, f.data)
		if err := errors.Join(err, w.Close()); err != nil {
			return err
		}
		r.Written = append(r.Written, f.path)
	}
	return nil
}

// The smoke test, in tests/ of the directory of the tests.
const (
	smokeSuite = "tests/01.smoke"
	smokeTest  = `# Written by stend init: the application answers HTTP inside the
# stand, with any status. {{host}} is vars.host of .stend/stend.yaml.
GET http://{{host}}/
[Options]
retry: 30
retry-interval: 1s
HTTP *
`
	smokeConf = `# The smoke test needs no reset of the database.
before = none
`
)

// gitignore is .stend/.gitignore.
const gitignore = `# Of this checkout only.
local.yaml
state/
`

// render returns the files of the project, the manifest last: when init
// stops before it, init can run again.
func (p *project) render() []file {
	var files []file
	if p.generated {
		files = append(files, file{composeFile, p.composeFile()})
	}
	if p.goCmd != "" {
		files = append(files, file{dockerFile, p.dockerfile()},
			file{dockerIgnore, p.dockerignore()})
	}
	if p.smoke {
		suite := path.Join(p.dir, smokeSuite)
		files = append(files,
			file{path.Join(suite, "01.app.hurl"), smokeTest},
			file{path.Join(suite, "suite.conf"), smokeConf})
	}
	return append(files, file{ignoreFile, gitignore},
		file{manifestFile, p.manifest()})
}

// text builds a YAML file with the TODO comments of its keys.
type text struct {
	b     strings.Builder
	todos []todo
	file  string
}

func (p *project) text(file string) *text {
	return &text{todos: p.todos, file: file}
}

// line writes s at the indent depth, two spaces each.
func (t *text) line(depth int, s string) {
	fmt.Fprintf(&t.b, "%s%s\n", strings.Repeat("  ", depth), s)
}

// todo writes the TODO comments of key at the indent depth.
func (t *text) todo(depth int, key string) {
	for _, td := range t.todos {
		if td.file == t.file && td.key == key {
			t.line(depth, "# TODO: "+td.text)
		}
	}
}

func (t *text) String() string {
	return t.b.String()
}

// manifest returns .stend/stend.yaml.
func (p *project) manifest() string {
	t := p.text(manifestFile)
	t.line(0, "# The stand of "+p.name+", written by stend init: stend up "+
		"starts it,")
	t.line(0, "# stend suite runs the tests in it and stend down removes it.")
	t.line(0, "version: "+strconv.Itoa(manifest.FormatVersion)+
		"  # of the format of this file, not of stend")
	t.todo(0, "project")
	t.line(0, "project: "+quote(p.name))
	t.line(0, "dir: "+quote(p.dir)+"  # holds tests/, mocks/ and scenarios/")
	if p.git != "" {
		t.line(0, "source: { git: "+flowItem(p.git)+" }  # its directory "+
			"here: see ~/.stend/config.yaml")
	} else {
		t.line(0, "source: "+quote(p.source)+"  # the sources of the "+
			"application")
	}
	if len(p.envFiles) > 0 {
		t.line(0, "env_files: "+flow(p.envFiles)+"  # for ${VAR} here and "+
			"in the compose files")
	}
	if p.goCmd != "" {
		t.line(0, "build:  # on this machine, before compose builds the images")
		t.todo(1, "build.run")
		t.line(1, "run:")
		t.line(2, "- "+quote("go build -trimpath ${STEND_COVER_FLAGS} -o bin/"+
			p.goCmd+" "+p.goPackage))
		t.line(1, `env: { GOOS: linux, CGO_ENABLED: "0" }`)
	}
	t.line(0, "compose:")
	t.line(1, "files: "+flow(p.files))
	t.line(0, "app:")
	t.line(1, "service: "+quote(p.app))
	t.todo(1, "app.port")
	t.line(1, "port: "+strconv.Itoa(p.port))
	t.line(1, "# health: /health  # answers 2xx once the application is ready")
	p.stendSection(t)
	t.line(0, "vars:  # variables of the hurl files, inside the stand")
	t.line(1, "host: "+quote(p.app+":"+strconv.Itoa(p.port)))
	stendPort := cmp.Or(p.stendPort, manifest.DefaultStendPort)
	t.line(1, "stend_host: "+quote("localhost:"+strconv.Itoa(stendPort))+
		"  # stend itself: mocks, SQL, history")
	t.line(0, "# reset:  # what remigrate of suite.conf runs")
	t.line(0, "#   remigrate:")
	t.line(0, "#     - { service: "+p.app+", run: <a command that recreates "+
		"the database> }")
	if p.goCmd != "" {
		t.line(0, "# coverage: { packages: ./... }  # of the application's code")
	}
	return t.String()
}

// stendSection writes the keys of the sidecar: the service and port of a
// described one, else its image and modules.
func (p *project) stendSection(t *text) {
	s := p.text(t.file)
	if p.stend != "" && p.stend != manifest.DefaultStendService {
		s.line(1, "service: "+quote(p.stend)+"  # described in the compose files")
	}
	s.todo(1, "stend.port")
	if p.stend != "" && p.stendPort != manifest.DefaultStendPort {
		s.line(1, "port: "+strconv.Itoa(p.stendPort))
	}
	s.todo(1, "stend.image")
	if p.stend == "" && !p.release {
		s.line(1, "# image: "+compose.ImageRepo+":X.Y.Z")
	}
	s.todo(1, "stend.postgres")
	if len(p.postgres) > 0 {
		s.line(1, "postgres:  # the database of stend db and of truncate resets")
		module(s, "stend.postgres", p.postgres)
	}
	s.todo(1, "stend.rabbitmq")
	if len(p.rabbitmq) > 0 {
		s.line(1, "rabbitmq:  # the broker of stend publish and of the consumers")
		module(s, "stend.rabbitmq", p.rabbitmq)
		s.line(1, "# consumers: [{ name: orders, exchange: orders, queue: "+
			"stend.orders }]")
	}
	if s.b.Len() > 0 {
		t.line(0, "stend:")
		t.b.WriteString(s.String())
	}
}

// module writes the values of the module key of the sidecar in the order
// of its keys (compose.ModuleKeys), with the TODO comments of those it
// lacks. A key it has no value for is left to its default.
func module(t *text, key string, values []keyValue) {
	for _, name := range compose.ModuleKeys(key) {
		t.todo(2, key+"."+name)
		i := slices.IndexFunc(values, func(kv keyValue) bool {
			return kv.key == name
		})
		if i >= 0 {
			t.line(2, name+": "+quote(values[i].value))
		}
	}
}

// composeFile returns .stend/compose.yml with the application.
func (p *project) composeFile() string {
	t := p.text(composeFile)
	t.line(0, "# The application, written by stend init. Paths are relative "+
		"to the project")
	t.line(0, "# directory; STEND_SOURCE is the directory of the sources.")
	t.line(0, "services:")
	t.line(1, p.app+":")
	t.line(2, "build:")
	t.todo(3, "build")
	t.line(3, "context: ${STEND_SOURCE:-.}")
	if p.goCmd != "" {
		t.line(3, "dockerfile: "+dockerFile+"  # copies the binary of "+
			"build.run")
	}
	t.line(2, `ports: ["`+strconv.Itoa(p.port)+`"]`)
	t.todo(2, "environment")
	if len(p.dependsOn) > 0 {
		t.line(2, "depends_on:")
		for _, d := range p.dependsOn {
			t.line(3, d.service+": { condition: "+d.condition+" }")
		}
	}
	t.todo(1, "services")
	return t.String()
}

// dockerfile returns .stend/Dockerfile, the image of the binary that
// build.run writes.
func (p *project) dockerfile() string {
	return fmt.Sprintf(`# The image of %[1]s, written by stend init: stend up builds the binary
# on this machine (build.run of %[2]s) and this copies it.
FROM alpine:3
COPY bin/%[1]s /usr/local/bin/%[1]s
ENTRYPOINT ["/usr/local/bin/%[1]s"]
`, p.goCmd, manifestFile)
}

// dockerignore returns .stend/Dockerfile.dockerignore, which docker takes
// for .stend/Dockerfile in place of the .dockerignore of the build context,
// the sources: the image needs the binary alone, which a .dockerignore of
// the sources often keeps out.
func (p *project) dockerignore() string {
	return "# The build context of Dockerfile, written by stend init: the " +
		"binary alone.\n*\n!bin/" + p.goCmd + "\n"
}

// workspace returns .stend/workspace.yaml of a stend of version.
func workspace(version string) string {
	image, ok := compose.ReleaseImage(version)
	if !ok {
		image = compose.ImageRepo + ":X.Y.Z"
	}
	return fmt.Sprintf(`# Defaults of the stend projects below this directory, written by stend init
# --workspace. A project's own files win over them, and paths are relative
# to each project. For example, the image of the sidecar:
#
# stend:
#   image: %s
`, image)
}

// quote returns s as a YAML scalar of a block: plain when YAML reads it
// back as the same string, else quoted.
func quote(s string) string {
	out, err := yaml.Marshal(s)
	q := strings.TrimSuffix(string(out), "\n")
	if err != nil || strings.Contains(q, "\n") {
		return strconv.Quote(s)
	}
	return q
}

// flowItem returns s as a YAML scalar of a flow list or map, where commas
// and brackets end a plain scalar.
func flowItem(s string) string {
	if strings.ContainsAny(s, ",[]{}") {
		return strconv.Quote(s)
	}
	return quote(s)
}

// flow returns items as a YAML flow list.
func flow(items []string) string {
	q := make([]string, len(items))
	for i, s := range items {
		q[i] = flowItem(s)
	}
	return "[" + strings.Join(q, ", ") + "]"
}
