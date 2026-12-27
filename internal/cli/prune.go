package cli

// stend prune: the stands of this machine whose project directory is gone,
// such as the copies of a checkout that was deleted while they ran. No
// checkout can remove them any more; prune does, after a yes.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
)

// pruneCommand is `stend prune`.
type pruneCommand struct {
	Yes bool `short:"y" long:"yes" description:"remove them without asking"`
}

func (c *pruneCommand) Execute(args []string) error {
	if err := noMore("prune", args); err != nil {
		return err
	}
	return runStands(c.run)
}

// run lists the stands whose project directory is gone and removes them,
// with their containers, networks and volumes, after a yes. Only the
// compose projects whose containers all carry environ.ManagedLabel are
// stands: prune leaves every other project alone.
func (c *pruneCommand) run(ctx context.Context, s *stands) error {
	p := &compose.Pruner{Runner: s.runner, Environ: s.Environ,
		Progress: s.stderr}
	all, err := p.Stands(ctx)
	if err != nil {
		return err
	}
	var gone []compose.Stand
	for _, st := range all {
		switch {
		case st.Prunable():
			gone = append(gone, st)
		case st.Gone:
			_, _ = fmt.Fprintf(s.stderr, "[WARN] %s was started in %s, which "+
				"is gone, but %d of its %d containers have no label %s: left "+
				"alone\n", st.ID, strings.Join(st.Dirs, ", "), st.Unmanaged,
				st.Containers, environ.ManagedLabel)
		}
	}
	if len(gone) == 0 {
		_, _ = fmt.Fprintln(s.stdout,
			"no stand whose project directory is gone")
		return nil
	}
	_, _ = fmt.Fprintln(s.stdout, "Stands whose project directory is gone:")
	tw := tabwriter.NewWriter(s.stdout, 0, 0, 2, ' ', 0)
	for _, st := range gone {
		_, _ = fmt.Fprintf(tw, "  %s\t%s\n", st.ID, strings.Join(st.Dirs, ", "))
	}
	_ = tw.Flush()
	if !c.Yes {
		yes, err := ask(s.stdin, s.stdout, "Remove them with their "+
			"containers, networks and volumes? [y/N] ")
		if err != nil {
			return err
		}
		if !yes {
			_, _ = fmt.Fprintln(s.stdout, "nothing removed")
			return nil
		}
	}
	var errs []error
	for _, st := range gone {
		if err := p.Remove(ctx, st.ID); err != nil {
			errs = append(errs, err)
			continue
		}
		_, _ = fmt.Fprintf(s.stdout, "%s removed\n", st.ID)
	}
	return errors.Join(errs...)
}

// ask writes question to w and reads the answer, a line, from r: y or yes
// is a yes. No answer, nil r included, is a no.
func ask(r io.Reader, w io.Writer, question string) (bool, error) {
	_, _ = fmt.Fprint(w, question)
	if !isTerminal(r) {
		// the answer is not typed after the question: end its line
		_, _ = fmt.Fprintln(w)
	}
	if r == nil {
		return false, nil
	}
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, nil
	}
	return false, nil
}
