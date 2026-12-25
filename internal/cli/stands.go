package cli

// The stands of a project with .stend/stend.yaml, as the commands of a
// stand see them: the project of the working directory, its manifest with
// its variables expanded, and its stands as stend up started them, which
// internal/stand loads.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/assanoff/stend/internal/coverage"
	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/manifest"
	"github.com/assanoff/stend/internal/stand"
	"github.com/assanoff/stend/internal/version"
)

// stands is what the commands of a stand work with. newStands fills it for
// this machine; tests give a fake driver.
type stands struct {
	// Loader loads the manifest and the stands of a project with the
	// environment stend was started with, before ./.env, and stend's home
	// directory, with config.yaml.
	stand.Loader
	// dir is the working directory, absolute.
	dir    string
	driver environ.Driver
	// driverTo returns a driver as driver is, with its progress on w: for
	// the copies of stend test --parallel, which work at the same time.
	driverTo func(w io.Writer) environ.Driver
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
	driverTo := func(w io.Writer) environ.Driver {
		return &compose.Driver{Version: v, Progress: w}
	}
	return &stands{
		Loader:        stand.Loader{Environ: startEnviron, Home: home},
		dir:           dir,
		driver:        driverTo(os.Stderr),
		driverTo:      driverTo,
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
	return s.Load(paths)
}

// notFound adds to the error of a missing manifest what to do about it.
func notFound(err error) error {
	return fmt.Errorf("%w: stend init writes one, -C names the directory "+
		"of a project", err)
}

// find returns the stand name of the project of the working directory, to
// work on a stand that may be up, as stend up started it (see
// stand.Loader.Open).
func (s *stands) find(name string) (*environ.Env, error) {
	env, err := s.Open(s.dir, name)
	if errors.Is(err, manifest.ErrNotFound) {
		return nil, notFound(err)
	}
	return env, err
}

// openHistory opens the history of stend's home, which holds the holds of
// the stands; nil when no run was ever recorded there, so that a command
// that only looks at holds makes no history.
func (s *stands) openHistory(ctx context.Context) (*history.Store, error) {
	if !history.Exists(s.Home) {
		return nil, nil
	}
	return history.Open(ctx, s.Home)
}

// holds returns the holds at now of the stands ids that are held: the
// agent runs nothing on them, and a person may be looking at them.
func (s *stands) holds(ctx context.Context, ids []string,
	now time.Time) (held map[string]history.Hold, err error) {
	h, err := s.openHistory(ctx)
	if h == nil || err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, h.Close()) }()
	all, err := h.Holds(ctx)
	if err != nil {
		return nil, err
	}
	held = map[string]history.Hold{}
	for _, id := range ids {
		if hold := all[id]; hold.Active(now) {
			held[id] = hold
		}
	}
	return held, nil
}

// release ends the hold of the stand id, which is gone: there is nothing
// left to look at. The history is not what the command is for: its error
// is a warning.
func (s *stands) release(ctx context.Context, id string) {
	err := func() (err error) {
		h, err := s.openHistory(ctx)
		if h == nil || err != nil {
			return err
		}
		defer func() { err = errors.Join(err, h.Close()) }()
		now := time.Now()
		hold, held, err := h.Held(ctx, id, now)
		if err != nil || !held {
			return err
		}
		if _, err := h.Release(ctx, id, ""); err != nil {
			return err
		}
		fmt.Fprintf(s.stdout, "its hold is released: it was held until %s "+
			"by %s\n", longTime(hold.Until, now), hold.Holder())
		return nil
	}()
	if err != nil {
		fmt.Fprintf(s.stderr, "[WARN] history: %s; a hold of %s stays\n",
			err, id)
	}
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
