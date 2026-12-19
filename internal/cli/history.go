package cli

// The commands that change the history of this machine (internal/history)
// as a person asks: queue a rerun of a run, cancel a run, hold a stand off
// the agent, and register the projects the pages of stend server show.
// They write the history directly, so they work while no server runs: the
// agent of stend server --agent picks a queued run up when it starts.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/stand"
	"github.com/assanoff/stend/internal/version"
)

// healthTimeout bounds the question to stend server whether its agent
// runs the queue.
const healthTimeout = 2 * time.Second

// rerunCommand is `stend rerun`.
type rerunCommand struct {
	Addr string `long:"addr" env:"STEND_SERVER_ADDR" value-name:"HOST:PORT" default:"127.0.0.1:7070" description:"the address of stend server, which is asked whether its agent runs the queue"`
	Args struct {
		ID string `positional-arg-name:"id" required:"yes" description:"the id of the run to repeat, or its start when no other run starts so"`
	} `positional-args:"yes" required:"yes"`
}

func (c *rerunCommand) Execute(args []string) error {
	if err := noMore("rerun", args); err != nil {
		return err
	}
	return withHistory(func(ctx context.Context, s *history.Store) error {
		return c.run(ctx, s, os.Stdout, os.Stderr, time.Now())
	})
}

// run queues a run that repeats the run the command names, on its
// project, directory and stand, and prints its id on w. What keeps it
// waiting at now goes to note: a person's hold of its stand, which the
// rerun keeps, and no agent at the address of stend server.
func (c *rerunCommand) run(ctx context.Context, s *history.Store, w,
	note io.Writer, now time.Time) error {
	id, err := s.RunID(ctx, c.Args.ID)
	if err != nil {
		return err
	}
	r, err := s.Rerun(ctx, id, history.TriggerRerun, version.String())
	if err != nil {
		return err
	}
	fmt.Fprintln(w, r.ID)
	// The notes are advice: the run is queued either way.
	if hold, held, err := s.Held(ctx, r.Stand, now); err == nil && held {
		fmt.Fprintf(note, "[INFO] the stand %s is held until %s by %s: "+
			"the run waits until then; stend env hold %s --release ends "+
			"the hold\n", r.Stand, longTime(hold.Until, now), holder(hold.By),
			r.Stand)
	}
	if !agentRuns(ctx, c.Addr) {
		fmt.Fprintf(note, "[INFO] no stend server --agent answers at "+
			"http://%s: the run waits in the queue until one runs\n", c.Addr)
	}
	return nil
}

// agentRuns tells whether stend server at addr answers that its agent
// executes the queue: GET /health is {"agent": true}. A server that does
// not answer in healthTimeout runs no agent.
func agentRuns(ctx context.Context, addr string) bool {
	ctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://"+addr+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var health struct {
		Agent bool `json:"agent"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<10)).Decode(&health)
	return err == nil && resp.StatusCode == http.StatusOK && health.Agent
}

// cancelCommand is `stend cancel`.
type cancelCommand struct {
	Args struct {
		ID string `positional-arg-name:"id" required:"yes" description:"the id of the run, or its start when no other run starts so"`
	} `positional-args:"yes" required:"yes"`
}

func (c *cancelCommand) Execute(args []string) error {
	if err := noMore("cancel", args); err != nil {
		return err
	}
	return withHistory(func(ctx context.Context, s *history.Store) error {
		return c.run(ctx, s, os.Stdout)
	})
}

// run cancels the run the command names: a queued run at once, a run the
// agent executes by asking the agent through its row. A run of stend
// suite in a terminal is refused: Ctrl-C there stops it.
func (c *cancelCommand) run(ctx context.Context, s *history.Store,
	w io.Writer) error {
	id, err := s.RunID(ctx, c.Args.ID)
	if err != nil {
		return err
	}
	r, err := s.RequestCancel(ctx, id)
	if err != nil {
		return err
	}
	if r.Status == history.Canceled {
		fmt.Fprintf(w, "run %s is canceled\n", r.ID)
		return nil
	}
	fmt.Fprintf(w, "cancel of run %s requested: the agent stops it, and "+
		"it ends canceled\n", r.ID)
	return nil
}

// envCommand is `stend env`.
type envCommand struct {
	Hold envHoldCmd `command:"hold" description:"hold a stand of the history, so that the agent runs nothing on it until the hold ends, or with --release end its hold"`
}

// envHoldCmd is `stend env hold`.
type envHoldCmd struct {
	For     time.Duration `long:"for" value-name:"DURATION" default:"30m" description:"how long the hold lasts"`
	Release bool          `long:"release" description:"end the hold of the stand instead, whoever holds it: a person or a failed run of the agent"`
	Args    struct {
		Env string `positional-arg-name:"env" required:"yes" description:"the stand: stend-<project>[_<name>], or <project>[/<name>]"`
	} `positional-args:"yes" required:"yes"`
}

func (c *envHoldCmd) Execute(args []string) error {
	if err := noMore("env hold", args); err != nil {
		return err
	}
	if !c.Release && c.For <= 0 {
		return fmt.Errorf("--for %s: want a duration above 0", c.For)
	}
	return withHistory(func(ctx context.Context, s *history.Store) error {
		return c.run(ctx, s, os.Stdout, time.Now())
	})
}

// run holds the stand the command names for --for from now, by a person,
// or with --release ends its hold.
func (c *envHoldCmd) run(ctx context.Context, s *history.Store,
	w io.Writer, now time.Time) error {
	e, err := knownStand(ctx, s, c.Args.Env)
	if err != nil {
		return err
	}
	if !c.Release {
		until := now.Add(c.For)
		if err := s.Hold(ctx, e.ID, until, history.ByUser); err != nil {
			return err
		}
		fmt.Fprintf(w, "%s is held until %s: the agent runs nothing on it "+
			"until then\n", e.ID, longTime(until, now))
		return nil
	}
	hold, held, err := s.Held(ctx, e.ID, now)
	if err != nil {
		return err
	}
	if _, err := s.Release(ctx, e.ID, ""); err != nil {
		return err
	}
	if !held {
		fmt.Fprintf(w, "%s is not held\n", e.ID)
		return nil
	}
	fmt.Fprintf(w, "%s is released: it was held until %s by %s\n", e.ID,
		longTime(hold.Until, now), holder(hold.By))
	return nil
}

// knownStand returns the stand of the history that arg names: its id,
// stend-<project>[_<name>], or <project>[/<name>]. The history knows the
// stands stend suite ran on.
func knownStand(ctx context.Context, s *history.Store,
	arg string) (history.Env, error) {
	envs, err := s.Envs(ctx)
	if err != nil {
		return history.Env{}, err
	}
	project, name, _ := strings.Cut(arg, "/")
	id := environ.IDPrefix + project
	if name != "" {
		id += "_" + name
	}
	for _, want := range []string{arg, id} {
		for _, e := range envs {
			if e.ID == want {
				return e, nil
			}
		}
	}
	return history.Env{}, fmt.Errorf("no stand %s in the history: name a "+
		"stand stend suite ran on, as stend-<project>[_<name>] or "+
		"<project>[/<name>]", arg)
}

// projectCommand is `stend project`.
type projectCommand struct {
	Add  projectAddCmd  `command:"add" description:"register the project of a directory for the pages of stend server: the project of its .stend/stend.yaml, or without one a project of the history only, named after the directory"`
	List projectListCmd `command:"list" description:"list the projects of the history: name, whether the agent can run it, directory"`
	Rm   projectRmCmd   `command:"rm" description:"hide a project from the projects of the history; its runs stay, and its next run brings it back"`
}

// projectAddCmd is `stend project add`.
type projectAddCmd struct {
	Args struct {
		Dir string `positional-arg-name:"dir" description:"the directory of the project, or one below it; the working directory by default"`
	} `positional-args:"yes"`
}

func (c *projectAddCmd) Execute(args []string) error {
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
func (c *projectAddCmd) run(ctx context.Context, s *history.Store,
	w io.Writer) error {
	dir, err := filepath.Abs(cmp.Or(c.Args.Dir, "."))
	if err != nil {
		return err
	}
	name, root, hasManifest, err := stand.ProjectOf(dir)
	if err != nil {
		return err
	}
	p, err := s.EnsureProject(ctx, name, root, hasManifest)
	if err != nil {
		return err
	}
	if !p.Manifest {
		fmt.Fprintf(w, "project %s added: %s; it has no "+
			".stend/stend.yaml, so the agent cannot run it\n", p.Name, p.Dir)
		return nil
	}
	fmt.Fprintf(w, "project %s added: %s\n", p.Name, p.Dir)
	return nil
}

// projectListCmd is `stend project list`.
type projectListCmd struct{}

func (c *projectListCmd) Execute(args []string) error {
	if err := noMore("project list", args); err != nil {
		return err
	}
	return withHistory(func(ctx context.Context, s *history.Store) error {
		return c.run(ctx, s, os.Stdout)
	})
}

// run prints the projects of the history by name, without those stend
// project rm hid.
func (c *projectListCmd) run(ctx context.Context, s *history.Store,
	w io.Writer) error {
	ps, err := s.Projects(ctx)
	if err != nil {
		return err
	}
	if len(ps) == 0 {
		fmt.Fprintln(w, "no projects")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tMANIFEST\tDIRECTORY")
	for _, p := range ps {
		has := "no"
		if p.Manifest {
			has = "yes"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", p.Name, has, p.Dir)
	}
	return tw.Flush()
}

// projectRmCmd is `stend project rm`.
type projectRmCmd struct {
	Args struct {
		Name string `positional-arg-name:"name" required:"yes" description:"the name of the project, as stend project list shows it"`
	} `positional-args:"yes" required:"yes"`
}

func (c *projectRmCmd) Execute(args []string) error {
	if err := noMore("project rm", args); err != nil {
		return err
	}
	return withHistory(func(ctx context.Context, s *history.Store) error {
		return c.run(ctx, s, os.Stdout)
	})
}

// run hides the project the command names; a project with a queued or
// running run is refused.
func (c *projectRmCmd) run(ctx context.Context, s *history.Store,
	w io.Writer) error {
	if err := s.RemoveProject(ctx, c.Args.Name); err != nil {
		return err
	}
	fmt.Fprintf(w, "project %s removed: its runs stay in the history, and "+
		"its next run brings it back\n", c.Args.Name)
	return nil
}
