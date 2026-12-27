package cli

// stend test: the local loop in one command. It brings the stand up as
// stend up does and runs the suites as stend suite does; it has no way of
// its own to do either.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/manifest"
	"github.com/assanoff/stend/internal/stand"
)

// testCommand is `stend test`.
type testCommand struct {
	suiteOpts

	Source   string `long:"source" value-name:"DIR" description:"directory of the application's sources, over the manifest and ~/.stend/config.yaml"`
	NoBuild  bool   `long:"no-build" description:"test a stand that is up as it runs, without building it again"`
	Parallel *int   `long:"parallel" value-name:"N" description:"run the suites on N copies of the stand side by side, 1 to 8; default: parallel of the manifest, else 1"`
	Args     struct {
		Dir string `positional-arg-name:"DIR" description:"the project, or a directory below it: the same as -C DIR, and relative to -C; default: here"`
	} `positional-args:"yes"`
}

// Execute runs stend test in the working directory, which is DIR already
// (see chdir).
func (c *testCommand) Execute(args []string) error {
	if err := noSuites("test", args); err != nil {
		return err
	}
	return runStands(c.run)
}

// run brings the stand up, runs the suites on it and prints where it is.
// The run is recorded before the stand is touched: a stand on which another
// recorded run is running is refused, not rebuilt under that run.
func (c *testCommand) run(ctx context.Context, s *stands) error {
	if err := checkVars(c.Vars); err != nil {
		return err
	}
	t, err := c.target(s)
	if err != nil {
		return err
	}
	warnStendURL(s.stderr)
	n, err := c.copies(t.env.Manifest)
	if err != nil {
		return err
	}
	if err := c.check(t); err != nil {
		return err
	}
	suites, _ := c.suites(t.root) // its error is one of the run below
	if err := c.findSource(s, t); err != nil {
		return err
	}
	// one suite, none or an error: the run on one stand below
	if n > 1 && len(suites) > 1 {
		return c.parallel(ctx, s, t, suites, min(n, len(suites)))
	}
	rec, err := startRecord(ctx, t)
	if err != nil {
		return err
	}
	env, _, err := c.bringUp(ctx, s, t.env)
	if err != nil {
		rec.finish(ctx, err, "", "")
		return err
	}
	t.env, t.srcErr = env, nil
	// after a failed or stopped run too: the stand stays up
	defer func() {
		c.where(ctx, s, env)
	}()
	suite := &suiteCommand{suiteOpts: c.suiteOpts, skipCover: !c.Report}
	return suite.recorded(ctx, t, rec)
}

// target returns the stand of the project of the working directory, which
// has to have a manifest.
func (c *testCommand) target(s *stands) (*target, error) {
	if err := environ.CheckName(c.Name); err != nil {
		return nil, err
	}
	off, err := manifestOff()
	if err != nil {
		return nil, err
	}
	if off {
		return nil, fmt.Errorf("%s=0 turns .stend/stend.yaml off, and "+
			"stend test brings up its stand: "+
			"stend suite tests a stend that runs (--url); "+
			"stend init writes a manifest", manifest.ManifestVar)
	}
	paths, err := manifest.Find(s.dir)
	if errors.Is(err, manifest.ErrNotFound) {
		return nil, fmt.Errorf("%w: stend test brings up the stand of the "+
			"manifest, which stend init writes; stend suite tests a stend "+
			"that runs (--url)", err)
	}
	if err != nil {
		return nil, err
	}
	m, vars, err := s.Load(paths)
	if err != nil {
		return nil, err
	}
	return s.target(m, vars, c.Name)
}

// findSource checks the sources of the stand of t before compose sees its
// files, which may need STEND_SOURCE even to look at the stand: --source, else
// those stend up last gave the stand, else those the manifest names. The error
// is that of stend check. The stand gets the sources of --source, unless
// --no-build may leave it with those it was built from.
func (c *testCommand) findSource(s *stands, t *target) error {
	settled := t.srcErr != nil || t.env.Source != "" || c.NoBuild
	if c.Source == "" && settled {
		return t.srcErr
	}
	// also without --source: a stend up that failed may have left a record
	// without sources
	src, err := s.Source(t.env.Manifest, t.env.Vars, c.Source)
	if err != nil {
		return err
	}
	if !c.NoBuild || t.env.Source == "" {
		t.env.Source, t.srcErr = src, nil
	}
	return nil
}

// bringUp returns the stand env up and built from the sources as they are
// now. A stand that is not up starts as stend up starts it; one that is up
// is built again with what stend up last gave it, env, but for --source, and
// compose recreates only what changed. With --no-build a stand whose application
// and sidecar run is left as it is, and built is false.
func (c *testCommand) bringUp(ctx context.Context, s *stands, env *environ.Env) (up *environ.Env, built bool, err error) {
	services, err := s.driver.Services(ctx, env)
	if err != nil {
		return nil, false, err
	}
	if c.asItRuns(s, env, services) {
		return env, false, nil
	}
	cmd := &upCommand{Name: c.Name, Source: c.Source}
	if len(services) > 0 {
		// a plain stend up would drop the flags the stand was started with
		cmd.Source = cmp.Or(c.Source, env.Source)
		cmd.FixedPorts = env.FixedPorts
		cmd.NoCover = !env.Cover
		_, _ = fmt.Fprintf(s.stderr, "[INFO] %s is up: building it again, "+
			"compose recreates what changed\n", env.ID())
	}
	up, err = cmd.start(ctx, s)
	return up, err == nil, err
}

// asItRuns tells whether --no-build leaves the stand env, which has
// services, as it is, and says so.
func (c *testCommand) asItRuns(s *stands, env *environ.Env, services []environ.Service) bool {
	if !c.NoBuild || !running(env, services) {
		return false
	}
	_, _ = fmt.Fprintf(s.stderr, "[INFO] --no-build: testing %s as it runs, "+
		"without building the sources again\n", env.ID())
	if c.Source != "" {
		_, _ = fmt.Fprintf(s.stderr, "[WARN] --source %s: not used, "+
			"--no-build leaves %s with the build it has\n", c.Source, env.ID())
	}
	return true
}

// running tells whether the sidecar and the application of the stand env
// run, among its services.
func running(env *environ.Env, services []environ.Service) bool {
	m := env.Manifest
	for _, name := range []string{m.Stend.Service, m.App.Service} {
		if _, err := stand.RunningService(env, services, name); err != nil {
			return false
		}
	}
	return true
}

// where prints the addresses of the stand env and how to remove it, also
// after a Ctrl-C. A stand that cannot be looked at is a warning: the result
// of the run stands.
func (c *testCommand) where(ctx context.Context, s *stands, env *environ.Env) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx),
		closeTimeout)
	defer cancel()
	services, err := s.driver.Services(ctx, env)
	if err != nil {
		_, _ = fmt.Fprintf(s.stderr, "[WARN] %v\n", err)
	} else {
		printStand(s.stdout, env.ID()+" stays up", env.Manifest, services)
	}
	_, _ = fmt.Fprintf(s.stdout, "Remove it with: %s\n", downHint(env))
}

// downHint returns the command that removes the stand env from the
// directory stend was started in: with -C when that directory is not of the
// project.
func downHint(env *environ.Env) string {
	root := env.Manifest.Paths.Root
	dir := startDir
	if dir == "" {
		// without a directory the hint names the project with -C
		dir, _ = os.Getwd()
	}
	hint := "stend "
	p, err := manifest.Find(dir)
	here := err == nil && environ.SameDir(p.Root, root)
	if !here {
		hint += "-C " + root + " "
	}
	hint += "down"
	if env.Name != "" {
		hint += " --name " + env.Name
	}
	return hint
}
