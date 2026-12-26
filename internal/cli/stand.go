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
	"sync"
	"time"

	"github.com/assanoff/stend/internal/coverage"
	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/manifest"
	"github.com/assanoff/stend/internal/stand"
)

const (
	// closeTimeout bounds the cleanup in the sidecar after a run, which may
	// follow a Ctrl-C.
	closeTimeout = 10 * time.Second
	// reportTimeout bounds the copy of the report out of the sidecar, and
	// stoppedTimeout that of a run that was stopped: its user, or the agent
	// that kills it later, waits.
	reportTimeout  = 2 * time.Minute
	stoppedTimeout = 5 * time.Second
	// reportAttempts is how many times that copy is tried, reportPause
	// apart: on a loaded machine its stream may end too early.
	reportAttempts = 3
	reportPause    = 100 * time.Millisecond
)

// testedStand is what the loop of stend suite and stend run does to the
// stand it tests: the resets of suite.conf, the application env of the
// matrix, and the options the files run with.
type testedStand interface {
	// reset applies a reset strategy of suite.conf: "", none,
	// truncate:<tables>, truncate-restart:<tables> or remigrate.
	reset(ctx context.Context, spec string) error
	// seed loads the seeds names of suite.conf, in their order.
	seed(ctx context.Context, names []string) error
	// appEnv recreates the application with vars, NAME=value, added to its
	// environment; no vars give it back the environment it started with.
	appEnv(ctx context.Context, vars []string) error
	// options returns opts as the files of the stand run with them: where
	// hurl runs, its variables and the report directory.
	options(opts hurl.Options) hurl.Options
	// saveReport puts the report of the files that ran into the report
	// directory, also when ctx has ended. It warns of every attempt that
	// failed; the error is that of the last one.
	saveReport(ctx context.Context) error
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
	m, vars, err := s.Load(paths)
	if err != nil {
		return nil, err
	}
	return s.target(m, vars, name)
}

// target returns the target that the stand name of the project m is, as
// stend up started it.
func (s *stands) target(m *manifest.Manifest, vars *manifest.Env,
	name string) (*target, error) {
	t := &target{root: m.Path(m.Dir), stdout: s.stdout, stderr: s.stderr,
		s: s, env: s.Env(m, vars, name)}
	t.report = t.env.ReportDir()
	// only the coverage report needs the sources
	var err error
	if t.srcErr, err = s.Started(t.env); err != nil {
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
				"stand", name, manifest.ManifestVar)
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
			"test the project without .stend/stend.yaml", err,
			manifest.ManifestVar)
	case err != nil:
		return manifest.Paths{}, false, err
	}
	return paths, true, nil
}

// manifestOff tells whether STEND_MANIFEST turns the manifest off.
func manifestOff() (bool, error) {
	v := os.Getenv(manifest.ManifestVar)
	if v == "" {
		return false, nil
	}
	on, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s=%s: set 0 to test the project "+
			"without .stend/stend.yaml, or 1", manifest.ManifestVar, v)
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
	services, err := stand.LiveServices(ctx, t.s.driver, env)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{m.Stend.Service, m.App.Service} {
		if _, err := stand.RunningService(env, services, name); err != nil {
			return nil, err
		}
	}
	base, err := stand.ServiceURL(env, services, m.Stend.Service,
		m.Stend.Port)
	if err != nil {
		return nil, err
	}
	return &manifestStand{
		driver: t.s.driver,
		env:    env,
		base:   base,
		hurl:   compose.NewHurl(t.s.driver, env),
		vars:   varArgs(m.Vars),
		report: t.report,
		stdout: t.stdout,
		stderr: t.stderr,
	}, nil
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
	// report is the directory of the report of the runs.
	report string
	stdout io.Writer
	stderr io.Writer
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
// those of opts, the matrix, the report in the report directory of the
// target and the output of hurl on that of the stand.
func (s *manifestStand) options(opts hurl.Options) hurl.Options {
	opts.Remote = s.hurl
	opts.Stdout, opts.Stderr = s.stdout, s.stderr
	opts.ReportDir = s.report
	opts.ExtraVars = slices.Concat(s.vars, opts.ExtraVars)
	return opts
}

// saveReport copies the report out of the sidecar, once for all files: hurl
// left one there for each. A copy that fails is tried again, reportAttempts
// in all, unless ctx has ended or the time for the copy is over.
func (s *manifestStand) saveReport(ctx context.Context) error {
	timeout := reportTimeout
	if ctx.Err() != nil {
		timeout = stoppedTimeout
	}
	copyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	for attempt := 1; ; attempt++ {
		err := s.hurl.CopyReport(copyCtx, s.report)
		if err == nil {
			return nil
		}
		fmt.Fprintf(s.stderr, "[WARN] report: %v (attempt %d of %d)\n", err,
			attempt, reportAttempts)
		if attempt == reportAttempts || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-copyCtx.Done():
			return err
		case <-time.After(reportPause):
		}
	}
}

// close removes what the runs left in the sidecar.
func (s *manifestStand) close() {
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	if err := s.hurl.Close(ctx); err != nil {
		fmt.Fprintf(s.stderr, "[WARN] %v\n", err)
	}
}

// cover builds the coverage report of the target t after a run on stands,
// one or the copies of a parallel run, whose counters add up (see
// buildCoverage), and tells whether it did. Its problems are warnings: the
// result of the run stands.
func (t *target) cover(ctx context.Context, stands ...*manifestStand) bool {
	built, err := t.buildCoverage(ctx, stands)
	if err != nil {
		fmt.Fprintf(t.stderr, "[WARN] coverage: %v\n", err)
	}
	return built
}

// buildCoverage builds the coverage report of the target t from the counters
// of those of stands whose application runs with coverage: it stops and
// starts the applications, so that they write their counters, then builds
// the report into the coverage report directory of t. It tells whether it
// built the report. One application that did not write its counters costs the
// report: it would show what its suites ran as not covered.
func (t *target) buildCoverage(ctx context.Context,
	stands []*manifestStand) (bool, error) {
	var with, without []*manifestStand
	for _, s := range stands {
		ok, err := s.counts()
		switch {
		case err != nil:
			return false, err
		case ok:
			with = append(with, s)
		default:
			without = append(without, s)
		}
	}
	if len(with) == 0 {
		return false, nil
	}
	for _, s := range without {
		fmt.Fprintf(t.stderr, "[WARN] coverage: %s runs without coverage: "+
			"what its suites ran is not in the report\n", s.env.ID())
	}
	if t.env.Source == "" {
		return false, fmt.Errorf("the report needs the sources of the "+
			"application: %w", sourcesUnknown(t.env, t.srcErr))
	}
	errs := make([]error, len(with))
	dirs := make([]string, len(with))
	var wg sync.WaitGroup
	for i, s := range with {
		dirs[i] = s.env.CoverDir()
		wg.Go(func() { errs[i] = s.flushCounters(ctx) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return false, err
	}
	err := writeCoverage(t.stdout, t.stderr, t.s.buildCoverage,
		coverage.Options{
			DataDirs: dirs,
			SrcDir:   t.env.Source,
			OutDir:   t.env.CoverReportDir(),
			Title:    t.env.Manifest.Project,
		})
	return err == nil, err
}

// counts tells whether the application of the stand runs with coverage: it
// writes its meta-data file when it starts.
func (s *manifestStand) counts() (bool, error) {
	if !s.env.Cover {
		return false, nil
	}
	dir := s.env.CoverDir()
	meta, err := filepath.Glob(filepath.Join(dir, "covmeta.*"))
	if err != nil {
		return false, err
	}
	if len(meta) == 0 {
		fmt.Fprintf(s.stderr, "[INFO] coverage: no counters in %s: the "+
			"application runs without coverage\n", dir)
	}
	return len(meta) > 0, nil
}

// flushCounters stops and starts the application of the stand, so that it
// writes its counters.
func (s *manifestStand) flushCounters(ctx context.Context) error {
	app := s.env.Manifest.App.Service
	fmt.Fprintf(s.stderr, "[INFO] coverage: stopping and starting %s, so "+
		"that it writes its counters\n", app)
	if err := s.driver.Stop(ctx, s.env, app); err != nil {
		return err
	}
	return s.driver.Start(ctx, s.env, app)
}
