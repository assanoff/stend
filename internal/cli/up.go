package cli

// The commands of the stands of a project with .stend/stend.yaml: up, down
// and ps. They find the project from the working directory (-C changes it)
// and run its stands through an environ.Driver, compose on this machine.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/assanoff/stend/internal/coverage"
	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/manifest"
	"github.com/assanoff/stend/internal/version"
)

// stateIgnore is the .gitignore of .stend/state/: nothing there belongs in
// git.
const stateIgnore = "*\n"

// upCommand is `stend up`.
type upCommand struct {
	Name       string `long:"name" value-name:"NAME" description:"start a copy of the stand named NAME, which runs beside the others"`
	Source     string `long:"source" value-name:"DIR" description:"directory of the application's sources, over the manifest and ~/.stend/config.yaml"`
	FixedPorts bool   `long:"fixed-ports" description:"publish the ports as the compose files write them, not on ephemeral ports of 127.0.0.1"`
	NoCover    bool   `long:"no-cover" description:"build and run the application without coverage"`
}

// downCommand is `stend down`.
type downCommand struct {
	Name    string `long:"name" value-name:"NAME" description:"remove the copy of the stand named NAME"`
	Volumes bool   `short:"v" long:"volumes" description:"also remove the volumes and the state of the stand"`
}

// psCommand is `stend ps`.
type psCommand struct{}

func (c *upCommand) Execute(args []string) error {
	if err := noMore("up", args); err != nil {
		return err
	}
	return runStands(c.run)
}

func (c *downCommand) Execute(args []string) error {
	if err := noMore("down", args); err != nil {
		return err
	}
	return runStands(c.run)
}

func (c *psCommand) Execute(args []string) error {
	if err := noMore("ps", args); err != nil {
		return err
	}
	return runStands(c.run)
}

// stands is what the commands of a stand work with. newStands fills it for
// this machine; tests give a fake driver.
type stands struct {
	// dir is the working directory, absolute.
	dir string
	// environ is the environment stend was started with, before ./.env;
	// nil is the environment of this process.
	environ []string
	// home is stend's home directory, with config.yaml.
	home   string
	driver environ.Driver
	// runner runs the docker commands that are not the driver's, those of
	// stend check; nil is compose.Exec.
	runner compose.Runner
	// version is the version of this binary: a generated sidecar runs its
	// image unless the manifest names one.
	version string
	// build runs build.run of a stand on this machine.
	build func(ctx context.Context, env *environ.Env) error
	// buildCoverage builds the coverage report of a stand.
	buildCoverage func(coverage.Options) (coverage.Summary, error)
	// browse opens a URL or a file path in a browser.
	browse func(url string) error
	stdin  io.Reader // the answers to questions, the input of exec
	stdout io.Writer // what the command shows
	stderr io.Writer // notes; the progress of the driver goes there too
}

// runStands runs cmd with the stands of this machine; Ctrl-C or SIGTERM
// ends its context.
func runStands(cmd func(context.Context, *stands) error) error {
	s, err := newStands()
	if err != nil {
		return err
	}
	ctx, stop := signalContext()
	defer stop()
	return cmd(ctx, s)
}

// signalContext returns a context that Ctrl-C or SIGTERM ends; stop
// releases it.
func signalContext() (ctx context.Context, stop context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt,
		syscall.SIGTERM)
}

// newStands returns the stands of this machine: docker compose, with the
// output of the build and of compose on stderr.
func newStands() (*stands, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	home, err := manifest.Home()
	if err != nil {
		return nil, err
	}
	v := version.String()
	return &stands{
		dir:           dir,
		environ:       startEnviron,
		home:          home,
		driver:        &compose.Driver{Version: v, Progress: os.Stderr},
		version:       v,
		build:         hostBuild(os.Stderr, nil),
		buildCoverage: coverage.Build,
		browse:        openURL,
		stdin:         os.Stdin,
		stdout:        os.Stdout,
		stderr:        os.Stderr,
	}, nil
}

// hostBuild returns the build of a stand on this machine, whose output goes
// to progress. GOARCH defaults to the architecture of the Docker server,
// which docker version, run by run, names; nil run is compose.Exec.
func hostBuild(progress io.Writer,
	run compose.Runner) func(context.Context, *environ.Env) error {
	return func(ctx context.Context, env *environ.Env) error {
		docker := &compose.Command{Environ: env.Environ, Runner: run}
		b := environ.Builder{Arch: docker.ServerArch, Progress: progress}
		return b.Build(ctx, env)
	}
}

// run builds and starts the stand, waits for its health and prints its
// addresses.
func (c *upCommand) run(ctx context.Context, s *stands) error {
	if err := environ.CheckName(c.Name); err != nil {
		return err
	}
	m, vars, err := s.project()
	if err != nil {
		return err
	}
	env := s.env(m, vars, c.Name)
	env.FixedPorts = c.FixedPorts
	env.Cover = env.Cover && !c.NoCover
	if env.Source, err = s.source(m, c.Source); err != nil {
		return err
	}
	if env.Source != "" {
		fmt.Fprintf(s.stderr, "[INFO] sources: %s\n", env.Source)
	}
	if err := writeStateIgnore(m); err != nil {
		return err
	}
	if err := s.build(ctx, env); err != nil {
		return err
	}
	if err := env.SaveStarted(); err != nil {
		return err
	}
	if err := s.driver.Provision(ctx, env); err != nil {
		return err
	}
	services, err := s.driver.Services(ctx, env)
	if err != nil {
		return err
	}
	printStand(s.stdout, env.ID()+" is up", m, services)
	return nil
}

// run stops and removes the stand; with -v also its volumes and its state
// directory. A stand that is not here is not an error.
func (c *downCommand) run(ctx context.Context, s *stands) error {
	env, err := s.find(c.Name)
	if err != nil {
		return err
	}
	up, err := s.exists(ctx, env)
	if err != nil {
		return err
	}
	if !up {
		fmt.Fprintf(s.stdout, "no stand %s here: nothing to remove\n", env.ID())
		return nil
	}
	if err := s.driver.Destroy(ctx, env, c.Volumes); err != nil {
		return err
	}
	if !c.Volumes {
		fmt.Fprintf(s.stdout, "%s is down\n", env.ID())
		return nil
	}
	if err := os.RemoveAll(env.StateDir()); err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return fmt.Errorf("%w; the containers may have written files "+
				"there as another user, such as root: remove %s by hand",
				err, env.StateDir())
		}
		return err
	}
	fmt.Fprintf(s.stdout, "%s is down, its volumes and state removed\n",
		env.ID())
	return nil
}

// run prints the stands of the project, or in the root of a workspace those
// of all its projects.
func (c *psCommand) run(ctx context.Context, s *stands) error {
	paths, err := manifest.Find(s.dir)
	if err == nil {
		m, vars, err := s.load(paths)
		if err != nil {
			return err
		}
		n, err := s.ps(ctx, m, vars, "")
		if n == 0 && err == nil {
			fmt.Fprintf(s.stdout, "no stand of %s is up\n", m.Project)
		}
		return err
	}
	if !errors.Is(err, manifest.ErrNotFound) {
		return err
	}
	// Find takes no project from the root of a workspace: it holds the
	// workspace file and the projects below.
	if !hurl.FileExists(manifest.WorkspaceFile(s.dir)) {
		return notFound(err)
	}
	roots, err := findProjects(s.dir)
	if err != nil {
		return err
	}
	var errs []error
	n := 0
	for _, root := range roots {
		rel, err := filepath.Rel(s.dir, root)
		if err != nil {
			rel = root
		}
		k, err := s.psProject(ctx, root, rel)
		n += k
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", rel, err))
		}
	}
	if n == 0 && len(errs) == 0 {
		fmt.Fprintln(s.stdout, "no stand of the projects here is up")
	}
	return errors.Join(errs...)
}

// psProject prints the stands of the project in root, dir in the
// workspace.
func (s *stands) psProject(ctx context.Context, root,
	dir string) (int, error) {
	paths, err := manifest.Find(root)
	if err != nil {
		return 0, err
	}
	m, vars, err := s.load(paths)
	if err != nil {
		return 0, err
	}
	return s.ps(ctx, m, vars, dir)
}

// ps prints the stands of the project m that have containers and returns
// how many; dir, when set, is the directory of the project in the
// workspace. Stands are found by their state directories (environ.Names).
// A stand whose containers belong to another checkout is left out: it is
// not a stand of this directory.
func (s *stands) ps(ctx context.Context, m *manifest.Manifest,
	vars *manifest.Env, dir string) (int, error) {
	names, err := environ.Names(m)
	if err != nil {
		return 0, err
	}
	var errs []error
	n := 0
	for _, name := range names {
		env := s.env(m, vars, name)
		// ps builds nothing: sources that cannot be found are left out
		if _, err := s.started(env); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", env.ID(), err))
			continue
		}
		services, err := s.driver.Services(ctx, env)
		switch {
		case errors.Is(err, environ.ErrForeign):
			continue
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", env.ID(), err))
			continue
		case len(services) == 0:
			continue
		}
		head := env.ID()
		if dir != "" {
			head += " (" + dir + ")"
		}
		printStand(s.stdout, head, m, services)
		n++
	}
	return n, errors.Join(errs...)
}

// project finds the project of the working directory and loads its
// manifest.
func (s *stands) project() (*manifest.Manifest, *manifest.Env, error) {
	paths, err := manifest.Find(s.dir)
	if errors.Is(err, manifest.ErrNotFound) {
		return nil, nil, notFound(err)
	}
	if err != nil {
		return nil, nil, err
	}
	return s.load(paths)
}

// notFound adds to the error of a missing manifest what to do about it.
func notFound(err error) error {
	return fmt.Errorf("%w: stend init writes one, -C names the directory "+
		"of a project", err)
}

// load loads the manifest of the project at paths, its variables expanded
// from the environment stend was started with.
func (s *stands) load(paths manifest.Paths) (*manifest.Manifest,
	*manifest.Env, error) {
	m, err := manifest.Load(paths)
	if err != nil {
		return nil, nil, err
	}
	vars, err := m.Expand(s.lookup)
	if err != nil {
		return nil, nil, err
	}
	return m, vars, nil
}

// lookup looks a variable up in the environment stend was started with.
func (s *stands) lookup(name string) (string, bool) {
	if s.environ == nil {
		return os.LookupEnv(name)
	}
	for _, kv := range s.environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			return v, true
		}
	}
	return "", false
}

// find returns the stand name of the project of the working directory, to
// work on a stand that may be up, as stend up started it (see started).
func (s *stands) find(name string) (*environ.Env, error) {
	if err := environ.CheckName(name); err != nil {
		return nil, err
	}
	m, vars, err := s.project()
	if err != nil {
		return nil, err
	}
	env := s.env(m, vars, name)
	if _, err := s.started(env); err != nil {
		return nil, err
	}
	return env, nil
}

// started sets the sources, the ports and the coverage of the stand env as
// stend up started it, with its flags: compose gets the same STEND_SOURCE,
// and the coverage report the same sources. A stand that no stend up
// started keeps the coverage of the manifest and gets the sources it
// names, when they are found: srcErr tells why they are not. The error is
// for the record of stend up that cannot be read.
func (s *stands) started(env *environ.Env) (srcErr, err error) {
	ok, err := env.LoadStarted()
	if err != nil || ok {
		return nil, err
	}
	env.Source, srcErr = s.source(env.Manifest, "")
	return srcErr, nil
}

// env returns the stand name of the project m; "" is the default stand.
// Coverage is on when the manifest has it.
func (s *stands) env(m *manifest.Manifest, vars *manifest.Env,
	name string) *environ.Env {
	return &environ.Env{
		Manifest: m,
		Vars:     vars,
		Name:     name,
		Cover:    m.Coverage != nil,
		Environ:  s.environ,
	}
}

// source returns the directory of the application's sources (see
// manifest.SourceDir); flag is --source, relative to the working
// directory. Only build.run needs them: a project that names them nowhere
// and has no build.run gets "".
func (s *stands) source(m *manifest.Manifest, flag string) (string, error) {
	cfg, err := manifest.LoadConfig(s.home)
	if err != nil {
		return "", err
	}
	named := flag != "" || m.Source != (manifest.Source{}) ||
		cfg.Sources[m.Project] != ""
	if !named && len(m.Build.Run) == 0 {
		return "", nil
	}
	return m.SourceDir(flag, cfg)
}

// exists tells whether the stand env is here: it has a state directory or
// containers.
func (s *stands) exists(ctx context.Context, env *environ.Env) (bool, error) {
	if _, err := os.Stat(env.StateDir()); err == nil {
		return true, nil
	}
	services, err := s.driver.Services(ctx, env)
	return len(services) > 0, err
}

// writeStateIgnore creates .stend/state/ of the project m with a .gitignore
// that keeps it out of git, for projects written by hand. An existing
// .gitignore is left as it is.
func writeStateIgnore(m *manifest.Manifest) error {
	dir := m.Paths.State()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, ".gitignore"),
		os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(stateIgnore)
	return errors.Join(err, f.Close())
}

// findProjects returns the projects below the workspace root dir: the
// directories with .stend/stend.yaml, but none in a hidden directory or
// inside another project.
func findProjects(dir string) ([]string, error) {
	var roots []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry,
		err error) error {
		switch {
		case err != nil && path == dir:
			return err
		case err != nil:
			return nil // a directory that cannot be read holds no project
		case !d.IsDir() || path == dir:
			return nil
		case strings.HasPrefix(d.Name(), "."):
			return filepath.SkipDir
		case hurl.FileExists(manifest.Paths{Root: path}.Manifest()):
			roots = append(roots, path)
			return filepath.SkipDir
		}
		return nil
	})
	return roots, err
}

// row is a line of a stand as up and ps show it.
type row struct {
	name, value string
}

// printStand prints head, then the rows of the stand of the project m that
// has services (see describe).
func printStand(w io.Writer, head string, m *manifest.Manifest,
	services []environ.Service) {
	fmt.Fprintln(w, head)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, r := range describe(m, services) {
		fmt.Fprintf(tw, "  %s\t%s\n", r.name, r.value)
	}
	_ = tw.Flush()
}

// describe returns the rows of a stand: the UI (the sidecar's stend.port)
// and the application (app.port) as URLs, then every service that
// publishes other ports on this machine or does not simply run, with its
// state.
func describe(m *manifest.Manifest, services []environ.Service) []row {
	var ui, app, rest []row
	for _, sv := range services {
		state := serviceState(sv)
		shown := false
		var ports []string
		for _, p := range sv.Ports {
			tcp := p.Protocol == "tcp"
			switch {
			case tcp && sv.Name == m.Stend.Service && p.Target == m.Stend.Port:
				ui = append(ui, row{"UI", join(state, "http://"+p.Addr)})
				shown = true
			case tcp && sv.Name == m.App.Service && p.Target == m.App.Port:
				app = append(app, row{sv.Name, join(state, "http://"+p.Addr)})
				shown = true
			default:
				ports = append(ports, portText(p))
			}
		}
		if shown {
			state = ""
		}
		if len(ports) > 0 || state != "" {
			rest = append(rest, row{sv.Name,
				join(state, strings.Join(ports, ", "))})
		}
	}
	return slices.Concat(ui, app, rest)
}

// serviceState returns the state of a service that does not simply run:
// "exited (2)", "unhealthy", "created"; "" for a running service that is
// healthy or has no health check.
func serviceState(sv environ.Service) string {
	switch {
	case sv.State == "exited":
		return fmt.Sprintf("exited (%d)", sv.ExitCode)
	case sv.State != "running":
		return sv.State
	case sv.Health != "" && sv.Health != "healthy":
		return sv.Health
	}
	return ""
}

// portText shows a published port: 127.0.0.1:49155 (5432), and
// 127.0.0.1:49156 (53/udp) for one that is not TCP.
func portText(p environ.Port) string {
	target := fmt.Sprint(p.Target)
	if p.Protocol != "tcp" {
		target += "/" + p.Protocol
	}
	return p.Addr + " (" + target + ")"
}

// join joins the parts that are not empty by two spaces.
func join(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool {
		return p == ""
	}), "  ")
}
