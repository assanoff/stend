package cli

// The stands of a project with .stend/stend.yaml, as the commands of a
// stand see them: the project of the working directory, its manifest with
// its variables expanded, and its stands as stend up started them.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/assanoff/stend/internal/coverage"
	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/manifest"
	"github.com/assanoff/stend/internal/version"
)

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
