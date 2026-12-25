package cli

// The stands that the stand of a project needs (needs of the manifest):
// other stend projects with the real neighbour services of the application.
// Each is a named copy of its project, named after the stand that needs it,
// so it runs beside the stands of its own project and those of other copies.
// They come up before the stand that needs them and go after it.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/manifest"
	"github.com/assanoff/stend/internal/stand"
)

// needName returns the name of the copies that the stand env needs: its
// project, with -<name> for a copy.
func needName(env *environ.Env) string {
	name := env.Manifest.Project
	if env.Name != "" {
		name += "-" + env.Name
	}
	return name
}

// needs returns the stands that env needs, in the order in which they come
// up: by name, each after those it needs itself. Their sources are not
// looked up.
func (s *stands) needs(env *environ.Env) ([]*environ.Env, error) {
	return s.needsOf(env, []string{env.Manifest.Paths.Root})
}

// needsOf is needs for the stand env that is needed along the project
// directories above, the last of which is its own.
func (s *stands) needsOf(env *environ.Env,
	above []string) ([]*environ.Env, error) {
	m := env.Manifest
	var all []*environ.Env
	dirs := map[string]string{} // the need of a project directory
	for _, as := range slices.Sorted(maps.Keys(m.Needs)) {
		key := "needs." + as
		dir := m.Path(m.Needs[as])
		paths, err := manifest.Find(dir)
		if errors.Is(err, manifest.ErrNotFound) ||
			err == nil && !environ.SameDir(paths.Root, dir) {
			return nil, m.Problem(key, "%s has no .stend/stend.yaml", dir)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		for _, up := range above {
			if environ.SameDir(up, dir) {
				return nil, m.Problem(key, "%s needs this project itself: "+
					"its stand would never come up", dir)
			}
		}
		if other, ok := dirs[paths.Root]; ok {
			return nil, m.Problem(key, "%s is needs.%s already", dir, other)
		}
		dirs[paths.Root] = as
		nm, vars, err := s.Load(paths)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		n := s.Env(nm, vars, needName(env))
		n.Cover = false // its coverage is that of its own suite
		n.NeededBy = &environ.NeededBy{Stand: env.ID(), As: as}
		below, err := s.needsOf(n, append(slices.Clone(above), dir))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		all = append(append(all, below...), n)
	}
	return all, nil
}

// needsToStart returns the stands that env needs with the sources their own
// projects and config.yaml name: --source names those of env alone.
func (s *stands) needsToStart(env *environ.Env) ([]*environ.Env, error) {
	needed, err := s.needs(env)
	if err != nil {
		return nil, err
	}
	for _, n := range needed {
		n.Source, err = s.Source(n.Manifest, n.Vars, "")
		if err != nil {
			return nil, fmt.Errorf("needs.%s: %w", n.NeededBy.As, err)
		}
	}
	return needed, nil
}

// needsRun checks that the sidecar and the application of every stand that
// env needs run.
func (s *stands) needsRun(ctx context.Context, env *environ.Env) error {
	needed, err := s.needs(env)
	if err != nil {
		return err
	}
	for _, n := range needed {
		if _, err := s.Started(n); err != nil {
			return err
		}
		services, err := s.driver.Services(ctx, n)
		if err != nil {
			return err
		}
		m := n.Manifest
		for _, name := range []string{m.Stend.Service, m.App.Service} {
			_, err := stand.RunningService(n, services, name)
			if err != nil {
				return fmt.Errorf("%w: %s needs %s, whose %s does not "+
					"run; stend up starts it", stand.ErrNotUp, env.ID(),
					n.ID(), name)
			}
		}
	}
	return nil
}

// printNeeds prints the addresses of the stands that env needs.
func (s *stands) printNeeds(ctx context.Context, env *environ.Env) error {
	needed, err := s.needs(env)
	if err != nil {
		return err
	}
	for _, n := range needed {
		if _, err := s.Started(n); err != nil {
			return err
		}
		services, err := s.driver.Services(ctx, n)
		if err != nil {
			return err
		}
		if len(services) == 0 {
			continue
		}
		printStand(s.stdout, fmt.Sprintf("%s (%s, needed by %s)", n.ID(),
			n.NeededBy.As, n.NeededBy.Stand), n.Manifest, services)
	}
	return nil
}

// checkStands refuses a run on n copies of the stand env that would take more
// than manifest.MaxParallel stands, with those that each copy needs.
func (s *stands) checkStands(env *environ.Env, n int) error {
	needed, err := s.needs(env)
	if err != nil {
		return err
	}
	each := 1 + len(needed)
	if n == 1 || n*each <= manifest.MaxParallel {
		return nil
	}
	return fmt.Errorf("--parallel %d: each copy needs %d stands beside its "+
		"own, %d stands in all, and stend runs %d at most: use --parallel %d",
		n, len(needed), n*each, manifest.MaxParallel,
		max(1, manifest.MaxParallel/each))
}

// removeNeeds removes the stands that env, which is gone, needed, the last
// started first. One that is not here is passed over, and one of another
// checkout is left alone with a warning.
func (c *downCommand) removeNeeds(ctx context.Context, s *stands,
	env *environ.Env) error {
	needed, err := s.needs(env)
	if err != nil {
		return fmt.Errorf("the stands that %s needs stay: %w", env.ID(), err)
	}
	var errs []error
	for _, n := range slices.Backward(needed) {
		by := n.NeededBy
		// removing needs no sources
		if _, err := s.Started(n); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", n.ID(), err))
			continue
		}
		n.NeededBy = cmp.Or(n.NeededBy, by)
		up, err := s.exists(ctx, n)
		if err == nil && !up {
			continue
		}
		if err == nil {
			err = c.removeOne(ctx, s, n)
		}
		switch {
		case errors.Is(err, environ.ErrForeign):
			fmt.Fprintf(s.stderr, "[WARN] %v\n", err)
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", n.ID(), err))
		}
	}
	return errors.Join(errs...)
}
