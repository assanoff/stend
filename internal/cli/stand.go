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
	// appEnvTimeout bounds, after a Ctrl-C, the restart that gives the
	// application its own environment back.
	appEnvTimeout = time.Minute
	// reportTimeout bounds the copy of the report out of the sidecar, and
	// stoppedTimeout that of a run that was stopped: its user
	// waits.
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
	options(opts hurl.Options) (hurl.Options, error)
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
func findTarget(name string, newStands func() (*stands, error)) (*target, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	paths, ok, err := findManifest(dir, name)
	if err != nil {
		return nil, err
	}
	if !ok {
		return &target{
			root: dir, report: "report", stdout: os.Stdout, stderr: os.Stderr,
		}, nil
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
func (s *stands) target(m *manifest.Manifest, vars *manifest.Env, name string) (*target, error) {
	env := s.Env(m, vars, name)
	srcErr, err := s.Started(env)
	if err != nil {
		return nil, err
	}
	return &target{
		root:   m.Path(m.Dir),
		report: env.ReportDir(),
		stdout: s.stdout,
		stderr: s.stderr,
		s:      s,
		env:    env,
		srcErr: srcErr, // only the coverage report needs the sources
	}, nil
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
		before := !hurl.QuerierResets(s.Before)
		between := len(s.Files) > 1 && !hurl.QuerierResets(s.Between)
		if before || between {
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

// openStand returns the stand of the manifest, which t has to have, checked
// that it is up: its sidecar and application run, and the sidecar's API has
// an address on this machine. A caller that runs hurl on the stand has to
// close it after the runs; without hurl there is nothing to close.
func (t *target) openStand(ctx context.Context) (*manifestStand, error) {
	env, m := t.env, t.env.Manifest
	services, err := stand.LiveServices(ctx, t.s.driver, env)
	if err != nil {
		return nil, err
	}
	sidecar, err := stand.RunningService(env, services, m.Stend.Service)
	if err != nil {
		return nil, err
	}
	_, err = stand.RunningService(env, services, m.App.Service)
	if err != nil {
		return nil, err
	}
	base, err := stand.ServiceURL(env, services, m.Stend.Service,
		m.Stend.Port)
	if err != nil {
		return nil, err
	}
	return &manifestStand{
		driver:  t.s.driver,
		env:     env,
		sidecar: sidecar,
		base:    base,
		hurl:    compose.NewHurl(t.s.driver, env),
		vars:    varArgs(m.Vars),
		report:  t.report,
		stdout:  t.stdout,
		stderr:  t.stderr,
	}, nil
}

// openTests is openStand for a run of test files: it refuses a sidecar that
// has not the test files of the project, warns when the manifest describes
// another stand than the one that is up, and gives the application its own
// environment back when a run that was killed left that of a matrix.
func (t *target) openTests(ctx context.Context) (*manifestStand, error) {
	st, err := t.openStand(ctx)
	if err != nil {
		return nil, err
	}
	if err := stand.CheckDirs(t.env, st.sidecar); err != nil {
		return nil, err
	}
	changed, err := t.env.ManifestChanged()
	if err != nil {
		return nil, err
	}
	if changed {
		_, _ = fmt.Fprintf(t.stderr, "[WARN] the manifest is not the one "+
			"%s was started with: stend up applies the change\n", t.env.ID())
	}
	if app := t.env.Manifest.App.Service; compose.EnvChanged(t.env, app) {
		_, _ = fmt.Fprintf(t.stderr, "[WARN] %s has the environment of a "+
			"matrix of an earlier run\n", app)
		if err := st.appEnv(ctx, nil); err != nil {
			return nil, fmt.Errorf("app-env-reset: %w", err)
		}
	}
	return st, nil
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
	// sidecar is its sidecar as openStand found it.
	sidecar environ.Service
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
		_, _ = fmt.Fprintf(s.stderr, "[INFO] remigrate: %s in %s\n",
			environ.Shown(step.Run), step.Service)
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
		_, _ = fmt.Fprintf(s.stderr, "[INFO] app-env: recreating %s with the "+
			"environment of the compose files\n", app)
		return s.driver.Restart(ctx, s.env, app, nil)
	}
	env := make(map[string]string, len(vars))
	for _, kv := range vars {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	_, _ = fmt.Fprintf(s.stderr, "[INFO] app-env: recreating %s with %s\n", app,
		strings.Join(vars, " "))
	return s.driver.Restart(ctx, s.env, app, env)
}

// resetAppEnv gives the application of st the environment it started with
// after a matrix, also when ctx has ended: the next run would test it with
// that of the last variant. The end of ctx leaves it appEnvTimeout.
func resetAppEnv(ctx context.Context, st testedStand) error {
	resetCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-time.After(appEnvTimeout):
			cancel()
		case <-resetCtx.Done():
		}
	})
	defer stop()
	return st.appEnv(resetCtx, nil)
}

// options runs hurl in the sidecar, with the vars of the manifest before
// those of opts, the matrix, the report in the report directory of the
// target and the output of hurl on that of the stand. hurl prefers a variable
// to one of a file, so the vars that the files of --vars name are left out:
// a flag wins over the manifest.
func (s *manifestStand) options(opts hurl.Options) (hurl.Options, error) {
	given, err := hurl.VarNames(opts.VarFiles)
	if err != nil {
		return opts, err
	}
	vars := slices.DeleteFunc(slices.Clone(s.vars), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return given[name]
	})
	opts.Remote = s.hurl
	opts.Stdout, opts.Stderr = s.stdout, s.stderr
	opts.ReportDir = s.report
	opts.ExtraVars = slices.Concat(vars, opts.ExtraVars)
	return opts, nil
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
		_, _ = fmt.Fprintf(s.stderr, "[WARN] report: %v (attempt %d of %d)\n",
			err, attempt, reportAttempts)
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

// close removes what the runs left in the sidecar, also when ctx has ended.
func (s *manifestStand) close(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
	defer cancel()
	if err := s.hurl.Close(ctx); err != nil {
		_, _ = fmt.Fprintf(s.stderr, "[WARN] %v\n", err)
	}
}

// cover builds the coverage report of the target t after a run on stands,
// one or the copies of a parallel run, whose counters add up (see
// buildCoverage), and tells whether it did. Its problems are warnings: the
// result of the run stands.
func (t *target) cover(ctx context.Context, stands ...*manifestStand) bool {
	built, err := t.buildCoverage(ctx, stands)
	if err != nil {
		_, _ = fmt.Fprintf(t.stderr, "[WARN] coverage: %v\n", err)
	}
	return built
}

// buildCoverage builds the coverage report of the target t from the counters
// of those of stands whose application runs with coverage: it stops and
// starts the applications, so that they write their counters, then builds
// the report into the coverage report directory of t. It tells whether it
// built the report. One application that did not write its counters costs the
// report: it would show what its suites ran as not covered.
func (t *target) buildCoverage(ctx context.Context, stands []*manifestStand) (bool, error) {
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
		if off := coverOff(t.env); off != "" {
			_, _ = fmt.Fprintf(t.stderr, "[INFO] coverage: no report: %s\n", off)
		}
		return false, nil
	}
	for _, s := range without {
		_, _ = fmt.Fprintf(t.stderr, "[WARN] coverage: %s runs without "+
			"coverage: what its suites ran is not in the report\n", s.env.ID())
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

// coverOff says that the stand env runs without the coverage its manifest has,
// and how to turn it on; it is empty for any other stand. The stand was up
// before the manifest had coverage, or stend up got --no-cover: its record
// does not tell which, so coverage is not turned on here.
func coverOff(env *environ.Env) string {
	if env.Cover || env.Manifest.Coverage == nil {
		return ""
	}
	up := "stend up"
	if env.Name != "" {
		up += " --name " + env.Name
	}
	return env.ID() + " was started without coverage, " + up + " turns it on"
}

// counts tells whether the application of the stand runs with coverage: it
// writes its meta-data file when it starts.
func (s *manifestStand) counts() (bool, error) {
	if !s.env.Cover {
		return false, nil
	}
	dir := s.env.CoverDir()
	binaries, err := coverage.MetaFiles(dir)
	if err != nil {
		return false, err
	}
	if binaries == 0 {
		_, _ = fmt.Fprintf(s.stderr, "[INFO] coverage: no counters in %s: the "+
			"application runs without coverage\n", dir)
	}
	return binaries > 0, nil
}

// flushCounters stops and starts the application of the stand, so that it
// writes its counters.
func (s *manifestStand) flushCounters(ctx context.Context) error {
	app := s.env.Manifest.App.Service
	_, _ = fmt.Fprintf(s.stderr, "[INFO] coverage: stopping and starting %s, "+
		"so that it writes its counters\n", app)
	if err := s.driver.Stop(ctx, s.env, app); err != nil {
		return err
	}
	return s.driver.Start(ctx, s.env, app)
}
