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
	"time"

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
// stands: prune leaves every other project alone, and the stands that are
// held (stend env hold) too.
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
			fmt.Fprintf(s.stderr, "[WARN] %s was started in %s, which is "+
				"gone, but %d of its %d containers have no label %s: left "+
				"alone\n", st.ID, strings.Join(st.Dirs, ", "), st.Unmanaged,
				st.Containers, environ.ManagedLabel)
		}
	}
	if len(gone) == 0 {
		fmt.Fprintln(s.stdout, "no stand whose project directory is gone")
		return nil
	}
	gone, err = c.leaveHeld(ctx, s, gone, time.Now())
	if err != nil || len(gone) == 0 {
		return err
	}
	fmt.Fprintln(s.stdout, "Stands whose project directory is gone:")
	tw := tabwriter.NewWriter(s.stdout, 0, 0, 2, ' ', 0)
	for _, st := range gone {
		fmt.Fprintf(tw, "  %s\t%s\n", st.ID, strings.Join(st.Dirs, ", "))
	}
	_ = tw.Flush()
	if !c.Yes {
		yes, err := ask(s.stdin, s.stdout, "Remove them with their "+
			"containers, networks and volumes? [y/N] ")
		if err != nil {
			return err
		}
		if !yes {
			fmt.Fprintln(s.stdout, "nothing removed")
			return nil
		}
	}
	var errs []error
	var removed []string
	for _, st := range gone {
		if err := p.Remove(ctx, st.ID); err != nil {
			errs = append(errs, err)
			continue
		}
		fmt.Fprintf(s.stdout, "%s removed\n", st.ID)
		removed = append(removed, st.ID)
	}
	// after all of them: a stand and those it needed share a network
	for _, id := range removed {
		if err := p.RemoveNeeds(ctx, id); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// leaveHeld lists the stands of gone that are held at now apart, as left
// alone, and returns the others: a hold keeps a stand for a person to look
// at. A history that cannot be read is an error: prune cannot tell the
// held stands.
func (c *pruneCommand) leaveHeld(ctx context.Context, s *stands,
	gone []compose.Stand, now time.Time) ([]compose.Stand, error) {
	ids := make([]string, len(gone))
	for i, st := range gone {
		ids[i] = st.ID
	}
	holds, err := s.holds(ctx, ids, now)
	if err != nil {
		return nil, fmt.Errorf("history: %w: prune cannot tell which stands "+
			"are held", err)
	}
	if len(holds) == 0 {
		return gone, nil
	}
	fmt.Fprintln(s.stdout, "Held stands whose project directory is gone, "+
		"left alone while held:")
	tw := tabwriter.NewWriter(s.stdout, 0, 0, 2, ' ', 0)
	var free []compose.Stand
	for _, st := range gone {
		hold, ok := holds[st.ID]
		if !ok {
			free = append(free, st)
			continue
		}
		fmt.Fprintf(tw, "  %s\t%s\theld until %s by %s\n", st.ID,
			strings.Join(st.Dirs, ", "), longTime(hold.Until, now),
			hold.Holder())
	}
	_ = tw.Flush()
	return free, nil
}

// ask writes question to w and reads the answer, a line, from r: y or yes
// is a yes. No answer, nil r included, is a no.
func ask(r io.Reader, w io.Writer, question string) (bool, error) {
	fmt.Fprint(w, question)
	if !isTerminal(r) {
		// the answer is not typed after the question: end its line
		fmt.Fprintln(w)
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
