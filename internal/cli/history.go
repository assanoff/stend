package cli

// stend project: the projects of the history of this machine
// (internal/history), which the pages of stend server show. The commands
// write the history directly, so they work while no server runs.

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"text/tabwriter"

	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/stand"
)

// projectCommand is `stend project`.
type projectCommand struct {
	Add  projectAddCommand  `command:"add" description:"register the project of a directory for the pages of stend server: the project of its .stend/stend.yaml, or without one a project of the history only, named after the directory"`
	List projectListCommand `command:"list" description:"list the projects of the history: name, whether it has .stend/stend.yaml, directory"`
	Rm   projectRmCommand   `command:"rm" description:"hide a project from the projects of the history; its runs stay, and its next run brings it back"`
}

// projectAddCommand is `stend project add`.
type projectAddCommand struct {
	Args struct {
		Dir string `positional-arg-name:"dir" description:"the directory of the project, or one below it; the working directory by default"`
	} `positional-args:"yes"`
}

func (c *projectAddCommand) Execute(args []string) error {
	if err := noMore("project add", args); err != nil {
		return err
	}
	return withHistory(func(ctx context.Context, s *history.Store) error {
		return c.run(ctx, s, os.Stdout)
	})
}

// run records the project of the directory the command names, as stend
// suite in that directory would: a known project gets the directory, and
// comes back when stend project rm hid it.
func (c *projectAddCommand) run(ctx context.Context, s *history.Store, w io.Writer) error {
	dir, err := filepath.Abs(cmp.Or(c.Args.Dir, "."))
	if err != nil {
		return err
	}
	ref, err := stand.ProjectOf(dir)
	if err != nil {
		return err
	}
	p, err := s.EnsureProject(ctx, ref.Name, ref.Dir, ref.Manifest)
	if err != nil {
		return err
	}
	if !p.Manifest {
		_, _ = fmt.Fprintf(w, "project %s added: %s; it has no "+
			".stend/stend.yaml\n", p.Name, p.Dir)
		return nil
	}
	_, _ = fmt.Fprintf(w, "project %s added: %s\n", p.Name, p.Dir)
	return nil
}

// projectListCommand is `stend project list`.
type projectListCommand struct{}

func (c *projectListCommand) Execute(args []string) error {
	if err := noMore("project list", args); err != nil {
		return err
	}
	return withHistory(func(ctx context.Context, s *history.Store) error {
		return c.run(ctx, s, os.Stdout)
	})
}

// run prints the projects of the history by name, without those stend
// project rm hid.
func (c *projectListCommand) run(ctx context.Context, s *history.Store, w io.Writer) error {
	ps, err := s.Projects(ctx)
	if err != nil {
		return err
	}
	if len(ps) == 0 {
		_, _ = fmt.Fprintln(w, "no projects")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tMANIFEST\tDIRECTORY")
	for _, p := range ps {
		has := "no"
		if p.Manifest {
			has = "yes"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", p.Name, has, p.Dir)
	}
	return tw.Flush()
}

// projectRmCommand is `stend project rm`.
type projectRmCommand struct {
	Args struct {
		Name string `positional-arg-name:"name" required:"yes" description:"the name of the project, as stend project list shows it"`
	} `positional-args:"yes" required:"yes"`
}

func (c *projectRmCommand) Execute(args []string) error {
	if err := noMore("project rm", args); err != nil {
		return err
	}
	return withHistory(func(ctx context.Context, s *history.Store) error {
		return c.run(ctx, s, os.Stdout)
	})
}

// run hides the project the command names; a project with a running run
// is refused.
func (c *projectRmCommand) run(ctx context.Context, s *history.Store, w io.Writer) error {
	if err := s.RemoveProject(ctx, c.Args.Name); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "project %s removed: its runs stay in the history, "+
		"and its next run brings it back\n", c.Args.Name)
	return nil
}
