package cli

// The stand that stend suite and stend run test. A project without
// .stend/stend.yaml, or any project with STEND_MANIFEST=0, is tested as
// before: make remigrates the database and recreates the application, and
// hurl runs on this machine (makeStand, in hurl.go). A project with one is
// tested inside the stand of its manifest: hurl runs in the sidecar, and the
// driver remigrates and recreates the application (manifestStand).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/assanoff/stend/internal/coverage"
	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/manifest"
)

// manifestVar turns the manifest off for the commands that test a project:
// with STEND_MANIFEST=0 they test it as a project without one, to compare
// both ways during a migration.
const manifestVar = "STEND_MANIFEST"

// closeTimeout bounds the cleanup in the sidecar after a run, which may
// follow a Ctrl-C.
const closeTimeout = 10 * time.Second

// stand is what the loop of stend suite and stend run does to the stand it
// tests: the resets of suite.conf, the application env of the matrix, and
// the options the files run with.
type stand interface {
	// reset applies a reset strategy of suite.conf: "", none,
	// truncate:<tables>, truncate-restart:<tables> or remigrate.
	reset(ctx context.Context, spec string) error
	// appEnv recreates the application with vars, NAME=value, added to its
	// environment; no vars give it back the environment it started with.
	appEnv(ctx context.Context, vars []string) error
	// options returns opts as the files of the stand run with them: where
	// hurl runs, its variables and the report directory.
	options(opts hurl.Options) hurl.Options
}

// target is what stend suite and stend run test, and where report and
// coverage find the reports.
type target struct {
	// root is the directory with tests/.
	root string
	// report is the directory of the report.
	report string
	stdout io.Writer
	stderr io.Writer

	// The stand of the project's manifest; nil env without one.
	s   *stands
	env *environ.Env
	// srcErr tells why env.Source is not known.
	srcErr error
}

// findTarget returns the target of the working directory: the stand name of
// the project's manifest, or, without one or with STEND_MANIFEST=0, the
// working directory, tested as before. newStands gives the stands of a
// project with a manifest.
func findTarget(name string,
	newStands func() (*stands, error)) (*target, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	paths, ok, err := findManifest(dir, name)
	if err != nil {
		return nil, err
	}
	if !ok {
		return &target{root: dir, report: "report", stdout: os.Stdout,
			stderr: os.Stderr}, nil
	}
	if err := environ.CheckName(name); err != nil {
		return nil, err
	}
	s, err := newStands()
	if err != nil {
		return nil, err
	}
	m, vars, err := s.load(paths)
	if err != nil {
		return nil, err
	}
	t := &target{root: m.Path(m.Dir), stdout: s.stdout, stderr: s.stderr,
		s: s, env: s.env(m, vars, name)}
	t.report = t.env.ReportDir()
	// only the coverage report needs the sources
	if t.srcErr, err = s.started(t.env); err != nil {
		return nil, err
	}
	return t, nil
}

// findPaths finds the project of a directory; a variable for the tests.
var findPaths = manifest.Find

// findManifest returns the files of the manifest of the project in dir; ok
// is false without one, or with STEND_MANIFEST=0. name, --name, needs the
// manifest. A manifest of another user names STEND_MANIFEST=0 too: these
// commands also test a project without one.
func findManifest(dir, name string) (manifest.Paths, bool, error) {
	off, err := manifestOff()
	if err != nil {
		return manifest.Paths{}, false, err
	}
	if off {
		if name != "" {
			return manifest.Paths{}, false, fmt.Errorf("--name %s: %s=0 "+
				"turns .stend/stend.yaml off, and with it the copies of its "+
				"stand", name, manifestVar)
		}
		return manifest.Paths{}, false, nil
	}
	paths, err := findPaths(dir)
	switch {
	case errors.Is(err, manifest.ErrNotFound) && name != "":
		return manifest.Paths{}, false, fmt.Errorf("--name %s: %w: only "+
			"the stand of a manifest has copies", name, err)
	case errors.Is(err, manifest.ErrNotFound):
		return manifest.Paths{}, false, nil
	case errors.Is(err, manifest.ErrUntrusted):
		return manifest.Paths{}, false, fmt.Errorf("%w; or set %s=0 to "+
			"test the project without .stend/stend.yaml", err, manifestVar)
	case err != nil:
		return manifest.Paths{}, false, err
	}
	return paths, true, nil
}

// manifestOff tells whether STEND_MANIFEST turns the manifest off.
func manifestOff() (bool, error) {
	v := os.Getenv(manifestVar)
	if v == "" {
		return false, nil
	}
	on, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s=%s: set 0 to test the project "+
			"without .stend/stend.yaml, or 1", manifestVar, v)
	}
	return !on, nil
}

// testsRoot returns the directory of the tests that stend run looks a
// suite up in, besides the working directory: "" without a manifest.
func (t *target) testsRoot() string {
	if t.env == nil {
		return ""
	}
	return t.root
}

// checkResets checks that the stand of the manifest can apply the resets of
// suites: one that remigrates needs reset.remigrate. Without a manifest make
// decides.
func (t *target) checkResets(suites []hurl.Suite) error {
	if t.env == nil || len(t.env.Manifest.Reset.Remigrate) > 0 {
		return nil
	}
	var names []string
	for _, s := range suites {
		if remigrates(s.Before) || len(s.Files) > 1 && remigrates(s.Between) {
			names = append(names, s.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	return t.env.Manifest.Problem("reset.remigrate", "not set, and %s "+
		"reset the database by remigrate, which is the default of before: "+
		"set the commands that recreate it, or set before and between to "+
		"none or truncate:<tables> in suite.conf", strings.Join(names, ", "))
}

// remigrates tells whether the reset strategy spec of suite.conf recreates
// the database by remigrate: the querier truncates, and a strategy it does
// not know falls back to remigrate.
func remigrates(spec string) bool {
	switch {
	case spec == "", spec == "none", strings.HasPrefix(spec, "truncate:"),
		strings.HasPrefix(spec, "truncate-restart:"):
		return false
	}
	return true
}

// openStand returns the stand of the manifest, checked that it is up: its
// sidecar and application run, and the sidecar's API has an address on
// this machine. It is nil without a manifest.
func (t *target) openStand(ctx context.Context) (*manifestStand, error) {
	if t.env == nil {
		return nil, nil
	}
	env, m := t.env, t.env.Manifest
	services, err := liveServices(ctx, t.s.driver, env)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{m.Stend.Service, m.App.Service} {
		if _, err := runningService(env, services, name); err != nil {
			return nil, err
		}
	}
	base, err := serviceURL(env, services, m.Stend.Service, m.Stend.Port)
	if err != nil {
		return nil, err
	}
	return &manifestStand{
		driver:        t.s.driver,
		env:           env,
		base:          base,
		hurl:          compose.NewHurl(t.s.driver, env),
		vars:          varArgs(m.Vars),
		srcErr:        t.srcErr,
		buildCoverage: t.s.buildCoverage,
		stdout:        t.stdout,
		stderr:        t.stderr,
	}, nil
}

// upHint returns the command that starts the stand env.
func upHint(env *environ.Env) string {
	if env.Name == "" {
		return "stend up"
	}
	return "stend up --name " + env.Name
}

// liveServices returns the services of the stand env that have a container;
// a stand without any is an error that says how to start it.
func liveServices(ctx context.Context, d environ.Driver,
	env *environ.Env) ([]environ.Service, error) {
	services, err := d.Services(ctx, env)
	if err != nil {
		return nil, err
	}
	if len(services) == 0 {
		return nil, fmt.Errorf("the stand %s is not up: %s starts it",
			env.ID(), upHint(env))
	}
	return services, nil
}

// runningService returns the service name of the stand env from its
// services, and an error when it has no container or does not run.
func runningService(env *environ.Env, services []environ.Service,
	name string) (environ.Service, error) {
	i := slices.IndexFunc(services, func(sv environ.Service) bool {
		return sv.Name == name
	})
	switch {
	case i < 0:
		return environ.Service{}, fmt.Errorf("%s of the stand %s has no "+
			"container: %s starts it", name, env.ID(), upHint(env))
	case services[i].State != "running":
		return environ.Service{}, fmt.Errorf("%s of the stand %s is %s: %s "+
			"starts it again", name, env.ID(), serviceState(services[i]),
			upHint(env))
	}
	return services[i], nil
}

// serviceURL returns the URL on this machine of the TCP port of the
// running service name of the stand env, from its services: the port is
// published where Docker put it when the container last started.
func serviceURL(env *environ.Env, services []environ.Service, name string,
	port int) (string, error) {
	sv, err := runningService(env, services, name)
	if err != nil {
		return "", err
	}
	if addr, ok := sv.Addr(port); ok {
		return "http://" + addr, nil
	}
	return "", fmt.Errorf("the port %d of %s of the stand %s is not "+
		"published on this machine: publish it in the compose files",
		port, name, env.ID())
}

// sourcesUnknown returns why the sources of the stand env are not known:
// srcErr, when finding them failed, else that nothing names them.
func sourcesUnknown(env *environ.Env, srcErr error) error {
	if srcErr != nil {
		return srcErr
	}
	return fmt.Errorf("set source in .stend/stend.yaml, or sources.%s in "+
		"config.yaml of stend's home", env.Manifest.Project)
}

// varArgs returns vars as name=value, sorted by name.
func varArgs(vars map[string]string) []string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		out = append(out, k+"="+vars[k])
	}
	return out
}

// manifestStand is the stand of a project's manifest: hurl runs in its
// sidecar, the querier there truncates, and the driver remigrates and
// recreates the application.
type manifestStand struct {
	driver environ.Driver
	env    *environ.Env
	// base is the base URL of the sidecar's API on this machine.
	base string
	hurl *compose.Hurl
	// vars are the vars of the manifest, as name=value.
	vars []string
	// srcErr tells why env.Source is not known.
	srcErr error
	// buildCoverage builds the coverage report.
	buildCoverage func(coverage.Options) (coverage.Summary, error)
	stdout        io.Writer
	stderr        io.Writer
}

func (s *manifestStand) reset(ctx context.Context, spec string) error {
	return reset(ctx, s.base, spec, s.stderr, func() error {
		return s.remigrate(ctx)
	})
}

// remigrate runs the commands of reset.remigrate, each in its service, and
// stops at the first that fails.
func (s *manifestStand) remigrate(ctx context.Context) error {
	m := s.env.Manifest
	if len(m.Reset.Remigrate) == 0 {
		return m.Problem("reset.remigrate", "not set: set the commands that "+
			"recreate the database")
	}
	for i, step := range m.Reset.Remigrate {
		fmt.Fprintf(s.stderr, "[INFO] remigrate: %s in %s\n", environ.Shown(step.Run),
			step.Service)
		code, err := s.driver.Exec(ctx, s.env, step.Service,
			[]string{"sh", "-e", "-c", step.Run},
			environ.Stdio{Stdout: s.stdout, Stderr: s.stderr})
		if err == nil && code != 0 {
			err = fmt.Errorf("exit status %d", code)
		}
		if err != nil {
			return m.Problem(fmt.Sprintf("reset.remigrate[%d]", i),
				"%s in %s: %v", environ.Shown(step.Run), step.Service, err)
		}
	}
	return nil
}

func (s *manifestStand) appEnv(ctx context.Context, vars []string) error {
	app := s.env.Manifest.App.Service
	if len(vars) == 0 {
		fmt.Fprintf(s.stderr, "[INFO] app-env: recreating %s with the "+
			"environment of the compose files\n", app)
		return s.driver.Restart(ctx, s.env, app, nil)
	}
	env := make(map[string]string, len(vars))
	for _, kv := range vars {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	fmt.Fprintf(s.stderr, "[INFO] app-env: recreating %s with %s\n", app,
		strings.Join(vars, " "))
	return s.driver.Restart(ctx, s.env, app, env)
}

// options runs hurl in the sidecar, with the vars of the manifest before
// those of opts, the matrix, and the report in the report directory of the
// stand.
func (s *manifestStand) options(opts hurl.Options) hurl.Options {
	opts.Remote = s.hurl
	opts.ReportDir = s.env.ReportDir()
	opts.ExtraVars = slices.Concat(s.vars, opts.ExtraVars)
	return opts
}

// close removes what the runs left in the sidecar.
func (s *manifestStand) close() {
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	if err := s.hurl.Close(ctx); err != nil {
		fmt.Fprintf(s.stderr, "[WARN] %v\n", err)
	}
}

// cover builds the coverage report of the stand after a run (see
// writeCoverage). Its problems are warnings: the result of the run stands.
func (s *manifestStand) cover(ctx context.Context) {
	if err := s.writeCoverage(ctx); err != nil {
		fmt.Fprintf(s.stderr, "[WARN] coverage: %v\n", err)
	}
}

// writeCoverage builds the coverage report of the stand when the
// application runs with coverage: it stops and starts the application, so
// that it writes its counters, then builds the report into the coverage
// report directory of the stand.
func (s *manifestStand) writeCoverage(ctx context.Context) error {
	env := s.env
	if !env.Cover {
		return nil
	}
	// an application with coverage writes its meta-data file when it starts
	meta, err := filepath.Glob(filepath.Join(env.CoverDir(), "covmeta.*"))
	if err != nil || len(meta) == 0 {
		fmt.Fprintf(s.stderr, "[INFO] coverage: no counters in %s: the "+
			"application runs without coverage\n", env.CoverDir())
		return nil
	}
	if env.Source == "" {
		return fmt.Errorf("the report needs the sources of the "+
			"application: %w", sourcesUnknown(env, s.srcErr))
	}
	app := env.Manifest.App.Service
	fmt.Fprintf(s.stderr, "[INFO] coverage: stopping and starting %s, so "+
		"that it writes its counters\n", app)
	if err := s.driver.Stop(ctx, env, app); err != nil {
		return err
	}
	if err := s.driver.Start(ctx, env, app); err != nil {
		return err
	}
	return writeCoverage(s.stdout, s.buildCoverage, coverage.Options{
		DataDir: env.CoverDir(),
		SrcDir:  env.Source,
		OutDir:  env.CoverReportDir(),
		Title:   env.Manifest.Project,
	})
}
