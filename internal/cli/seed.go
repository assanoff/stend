package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/hurl"
)

// seedCommand is `stend seed`: it loads seeds, ready data in seeds/<name>.sql
// beside tests/, as suites with seed in suite.conf do after a reset.
type seedCommand struct {
	Name string `long:"name" value-name:"NAME" description:"load them into the database of the copy of the stand named NAME"`
	Args struct {
		Seeds []string `positional-arg-name:"SEED" required:"1" description:"the name of a file in seeds/, without .sql"`
	} `positional-args:"yes"`
}

func (c *seedCommand) Execute([]string) error {
	t, err := findTarget(c.Name, newStands)
	if err != nil {
		return err
	}
	ctx, stop := signalContext()
	defer stop()
	return c.run(ctx, t)
}

// run loads the seeds into the database of the target t.
func (c *seedCommand) run(ctx context.Context, t *target) error {
	asked := []hurl.Suite{{Name: "stend seed", Seed: c.Args.Seeds}}
	if err := t.checkSeeds(asked); err != nil {
		return err
	}
	ms, err := t.openStand(ctx)
	if err != nil {
		return err
	}
	// hurl does not run: ms leaves nothing to close in the sidecar
	if err := ms.seed(ctx, c.Args.Seeds); err != nil {
		return err
	}
	_, err = fmt.Fprintf(t.stdout, "%s: loaded %s\n", t.env.ID(),
		strings.Join(c.Args.Seeds, ", "))
	return err
}

// checkSeeds returns why the seeds of suites cannot be loaded.
func (t *target) checkSeeds(suites []hurl.Suite) error {
	var errs []error
	for _, s := range suites {
		add := func(err error) {
			errs = append(errs, fmt.Errorf("%s: %w", s.Name, err))
		}
		switch {
		case len(s.Seed) == 0:
		case t.env == nil:
			add(errors.New("seeds need .stend/stend.yaml with reset.seed: " +
				"stend init writes the file"))
		case t.env.Manifest.Reset.Seed.Run == "":
			add(t.env.Manifest.Problem("reset.seed", "not set: set the command "+
				"that loads SQL from its stdin, as { service: postgres, run: "+
				"psql -v ON_ERROR_STOP=1 -U <user> -d <database> }"))
		case s.Before == "none":
			add(errors.New("seed with before = none in suite.conf: a second " +
				"run would load it over the data of the first; set before to " +
				"truncate:<tables> or remigrate"))
		default:
			for _, name := range s.Seed {
				if !hurl.FileExists(seedPath(t.root, name)) {
					add(fmt.Errorf("no file seeds/%s.sql: add it", name))
				}
			}
		}
	}
	return errors.Join(errs...)
}

// seedPath returns the file of the seed name beside tests/ of root.
func seedPath(root, name string) string {
	return filepath.Join(root, "seeds", name+".sql")
}

// resetAndSeed applies the reset strategy spec to st, then loads seeds.
func resetAndSeed(ctx context.Context, st testedStand, spec string,
	seeds []string) error {
	if err := st.reset(ctx, spec); err != nil {
		return err
	}
	return st.seed(ctx, seeds)
}

// seed has nothing to load: checkSeeds refuses seeds without a manifest.
func (makeStand) seed(context.Context, []string) error { return nil }

// seed runs the command of reset.seed for every seed, with the file as its
// stdin, and stops at the first that fails. Its stdout, a line for every
// statement, is dropped; its stderr is in the error, or shown on success.
func (s *manifestStand) seed(ctx context.Context, names []string) error {
	m := s.env.Manifest
	step := m.Reset.Seed
	for _, name := range names {
		f, err := os.Open(seedPath(m.Path(m.Dir), name))
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(s.stderr, "[INFO] seed: %s in %s\n", name,
			step.Service)
		var stderr bytes.Buffer
		code, err := s.driver.Exec(ctx, s.env, step.Service,
			[]string{"sh", "-e", "-c", step.Run},
			environ.Stdio{Stdin: f, Stderr: &stderr})
		_ = f.Close()
		if err == nil && code != 0 {
			err = fmt.Errorf("exit status %d: %s", code,
				strings.TrimSpace(stderr.String()))
		}
		if err != nil {
			return fmt.Errorf("seed %s: %w", name, m.Problem("reset.seed.run",
				"%s in %s: %v", environ.Shown(step.Run), step.Service, err))
		}
		_, _ = stderr.WriteTo(s.stderr)
	}
	return nil
}
