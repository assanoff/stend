package cli

// stend runs: the runs of the history of this machine (internal/history),
// which every stend suite records: list them, or show one.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/assanoff/stend/internal/history"
	"github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/manifest"
)

// runsCommand is `stend runs`.
type runsCommand struct {
	List runsListCmd `command:"list" description:"list the runs of the history, newest first: id, project and copy of the stand, status, passed and failed files, start and duration"`
	Show runsShowCmd `command:"show" description:"show a run of the history: its inputs, its results by suite, failed first, and the paths of its report, coverage report and log"`
}

// runsListCmd is `stend runs list`.
type runsListCmd struct {
	Project string `long:"project" value-name:"NAME" description:"only the runs of the project NAME"`
	Limit   int    `long:"limit" value-name:"N" default:"20" description:"the newest N runs"`
	All     bool   `long:"all" description:"every run, not only the newest --limit"`
}

func (c *runsListCmd) Execute(args []string) error {
	if err := noMore("runs list", args); err != nil {
		return err
	}
	if c.Limit < 1 && !c.All {
		return fmt.Errorf("--limit %d: want 1 or more, or --all for every "+
			"run", c.Limit)
	}
	return withHistory(func(ctx context.Context, s *history.Store) error {
		return c.run(ctx, s, os.Stdout, time.Now())
	})
}

// runsShowCmd is `stend runs show`.
type runsShowCmd struct {
	Args struct {
		ID string `positional-arg-name:"id" required:"yes" description:"the id of the run, or its start when no other run starts so"`
	} `positional-args:"yes" required:"yes"`
}

func (c *runsShowCmd) Execute(args []string) error {
	if err := noMore("runs show", args); err != nil {
		return err
	}
	return withHistory(func(ctx context.Context, s *history.Store) error {
		return c.run(ctx, s, os.Stdout, time.Now())
	})
}

// withHistory runs fn with the history of stend's home, once the runs
// whose process went away are marked interrupted: they show as they are.
func withHistory(fn func(context.Context, *history.Store) error) (err error) {
	ctx, stop := signalContext()
	defer stop()
	home, err := manifest.Home()
	if err != nil {
		return err
	}
	s, err := history.Open(ctx, home)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, s.Close()) }()
	if _, err := s.InterruptStale(ctx); err != nil {
		return err
	}
	return fn(ctx, s)
}

// listWidth is the width of a terminal that the lines of runs list fit.
const listWidth = 80

// run prints the runs the command selects as a table, newest first; now,
// in the location the times are shown in, is the end of the running runs.
func (c *runsListCmd) run(ctx context.Context, s *history.Store,
	w io.Writer, now time.Time) error {
	f := history.RunFilter{Project: c.Project, Limit: c.Limit}
	if c.All {
		f.Limit = 0
	}
	runs, err := s.Runs(ctx, f)
	if err != nil {
		return err
	}
	if len(runs) == 0 {
		if c.Project != "" {
			fmt.Fprintf(w, "no runs of the project %s\n", c.Project)
			return nil
		}
		fmt.Fprintln(w, "no runs")
		return nil
	}
	envs, err := s.Envs(ctx)
	if err != nil {
		return err
	}
	holds := make(map[string]history.Hold, len(envs))
	for _, e := range envs {
		holds[e.ID] = e.Hold
	}
	rows := [][]string{
		{"ID", "PROJECT", "STATUS", "PASS", "FAIL", "STARTED", "TIME"},
	}
	for _, r := range runs {
		rows = append(rows, listRow(r, holds[r.Stand], now))
	}
	printTable(w, rows, 1, listWidth)
	return nil
}

// listRow returns the cells of the run r in runs list, at now: its stand
// has the hold hold. A run that has not started ends with its state.
func listRow(r history.Run, hold history.Hold, now time.Time) []string {
	state := string(r.Status)
	switch {
	case r.Status == history.Queued && hold.Active(now):
		state = "waiting: held until " + shortTime(hold.Until, now)
	case r.Status == history.Running && r.CancelRequested:
		state = "canceling"
	}
	project := r.Project
	if r.Name != "" {
		project += "/" + r.Name
	}
	row := []string{r.ID, project, state}
	if r.StartedAt.IsZero() {
		return row
	}
	return append(row, strconv.Itoa(r.Passed), strconv.Itoa(r.Failed),
		shortTime(r.StartedAt, now), duration(runTime(r, now)))
}

// runTime returns how long the run r ran, or has run by now.
func runTime(r history.Run, now time.Time) time.Duration {
	end := r.FinishedAt
	if end.IsZero() {
		end = now
	}
	return end.Sub(r.StartedAt)
}

// shortTime returns t as runs list shows it: Dec 19 10:23, in the
// location of now.
func shortTime(t, now time.Time) string {
	return t.In(now.Location()).Format("Jan 02 15:04")
}

// longTime returns t as runs show shows it: 2026-12-19 10:23:05, in the
// location of now.
func longTime(t, now time.Time) string {
	return t.In(now.Location()).Format(time.DateTime)
}

// duration returns d for a person: 45s, 3m05s, 1h02m.
func duration(d time.Duration) string {
	d = max(d.Round(time.Second), 0)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", d/time.Second)
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", d/time.Minute,
			d%time.Minute/time.Second)
	}
	return fmt.Sprintf("%dh%02dm", d/time.Hour, d%time.Hour/time.Minute)
}

// printTable prints rows of cells to w in columns two spaces apart, each
// as wide as its widest cell. A row may have fewer cells than the others:
// its last cell then runs on over the columns after it and widens none.
// When a line would be wider than width, the cells of the column fit are
// cut, down to the width of its first cell, the head.
func printTable(w io.Writer, rows [][]string, fit, width int) {
	n := 0
	for _, r := range rows {
		n = max(n, len(r))
	}
	widths := make([]int, n)
	for _, r := range rows {
		for i, c := range r {
			if i < len(r)-1 || len(r) == n {
				widths[i] = max(widths[i], cellWidth(c))
			}
		}
	}
	over := 0
	for _, r := range rows {
		line := cellWidth(r[len(r)-1])
		for i := range len(r) - 1 {
			line += widths[i] + 2
		}
		over = max(over, line-width)
	}
	widths[fit] = max(widths[fit]-over, cellWidth(rows[0][fit]))
	for _, r := range rows {
		var b strings.Builder
		for i, c := range r {
			if i == len(r)-1 && len(r) < n {
				b.WriteString(c)
				break
			}
			if i == fit {
				c = cut(c, widths[i])
			}
			b.WriteString(c)
			b.WriteString(strings.Repeat(" ", widths[i]-cellWidth(c)+2))
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}
}

// cellWidth returns the width of the cell c in a terminal: a column per
// character.
func cellWidth(c string) int {
	return utf8.RuneCountInString(c)
}

// cut returns c cut to n characters, its end marked by an ellipsis.
func cut(c string, n int) string {
	if cellWidth(c) <= n {
		return c
	}
	return string([]rune(c)[:n-1]) + "…"
}

// run prints the run the command names: its inputs and state, its results
// by suite and the paths of its files; now, in the location the times are
// shown in, is the end of a running run.
func (c *runsShowCmd) run(ctx context.Context, s *history.Store,
	w io.Writer, now time.Time) error {
	id, err := s.RunID(ctx, c.Args.ID)
	if err != nil {
		return err
	}
	r, err := s.Run(ctx, id)
	if err != nil {
		return err
	}
	hold, _, err := s.Held(ctx, r.Stand, now)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, f := range runFields(r, hold, now) {
		fmt.Fprintf(tw, "%s\t%s\n", f.name, f.value)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(w)
	if err := printResults(w, r.Results); err != nil {
		return err
	}
	fmt.Fprintln(w)
	return printRunFiles(w, r, s.RunDir(r.ID))
}

// runFields returns the inputs of the run r and its state at now, as runs
// show prints them; hold is the hold of its stand at now.
func runFields(r history.Run, hold history.Hold, now time.Time) []row {
	stand := "none: tested without .stend/stend.yaml"
	if r.Stand != "" {
		stand = r.Stand
	}
	if r.Name != "" {
		stand += " (the copy " + r.Name + ")"
	}
	rev := "unknown: not in git"
	if r.Revision != "" {
		rev = r.Revision
	}
	if r.Dirty {
		rev += " (uncommitted changes)"
	}
	f := []row{
		{"run", r.ID},
		{"project", r.Project},
		{"directory", r.Dir},
		{"stand", stand},
		{"trigger", string(r.Trigger)},
	}
	if r.RerunOf != "" {
		f = append(f, row{"rerun of", r.RerunOf})
	}
	f = append(f, row{"revision", rev}, row{"stend", r.StendVersion},
		row{"status", runStatusText(r, hold, now)})
	if !r.StartedAt.IsZero() {
		f = append(f, row{"files", fmt.Sprintf("%d passed, %d failed of %d",
			r.Passed, r.Failed, r.Total)})
	}
	f = append(f, row{"created", longTime(r.CreatedAt, now)})
	if !r.StartedAt.IsZero() {
		f = append(f, row{"started", longTime(r.StartedAt, now)})
	}
	if !r.FinishedAt.IsZero() {
		f = append(f, row{"finished", longTime(r.FinishedAt, now)})
	}
	if !r.StartedAt.IsZero() {
		f = append(f, row{"duration", duration(runTime(r, now))})
	}
	if r.Error != "" {
		f = append(f, row{"error", r.Error})
	}
	return f
}

// runStatusText returns the state of the run r at now as runs show prints
// it; hold is the hold of its stand at now.
func runStatusText(r history.Run, hold history.Hold, now time.Time) string {
	switch {
	case r.Status == history.Queued && hold.Active(now):
		return fmt.Sprintf("queued, waiting: the stand is held until %s "+
			"by %s", longTime(hold.Until, now), holder(hold.By))
	case r.Status == history.Running && r.CancelRequested:
		return fmt.Sprintf("running (pid %d), cancel requested", r.PID)
	case r.Status == history.Running:
		return fmt.Sprintf("running (pid %d)", r.PID)
	}
	return string(r.Status)
}

// holder names who holds a stand, by as the history records it.
func holder(by string) string {
	if by == history.ByUser {
		return "a person"
	}
	return "the failed run " + by
}

// printResults prints the results of a run by suite, in the order the
// suites ran, failed first in each suite; the results of a suite with a
// matrix carry their variants.
func printResults(w io.Writer, results []history.Result) error {
	if len(results) == 0 {
		fmt.Fprintln(w, "no results")
		return nil
	}
	var suites []string
	bySuite := map[string][]history.Result{}
	for _, res := range results {
		suite, _ := suiteFile(res.File)
		if _, ok := bySuite[suite]; !ok {
			suites = append(suites, suite)
		}
		bySuite[suite] = append(bySuite[suite], res)
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, suite := range suites {
		list := bySuite[suite]
		slices.SortStableFunc(list, func(a, b history.Result) int {
			return failedFirst(a.OK) - failedFirst(b.OK)
		})
		matrix := slices.ContainsFunc(list, func(r history.Result) bool {
			return r.Variant != ""
		})
		fmt.Fprintln(tw, suite)
		for _, res := range list {
			mark := "ok"
			if !res.OK {
				mark = "FAIL"
			}
			_, file := suiteFile(res.File)
			switch {
			case res.Variant != "":
				file += "\t[" + res.Variant + "]"
			case matrix:
				file += "\t"
			}
			fmt.Fprintf(tw, "  %s\t%s\t%d/%d asserts\t%d ms\n", mark, file,
				res.AssertsOK, res.Asserts, res.TimeMS)
		}
	}
	return tw.Flush()
}

// failedFirst orders a result that failed before one that passed.
func failedFirst(ok bool) int {
	if ok {
		return 1
	}
	return 0
}

// suiteFile returns the suite of file, a path of the project with slashes
// (tests/<suite>/<file>.hurl), and the file in the suite.
func suiteFile(file string) (suite, name string) {
	rest, _ := strings.CutPrefix(file, "tests/")
	suite, name, ok := strings.Cut(rest, "/")
	if !ok {
		return path.Dir(file), path.Base(file)
	}
	return suite, name
}

// printRunFiles prints the paths of the files of the run r that its
// directory dir holds: the report, the coverage report and the log.
func printRunFiles(w io.Writer, r history.Run, dir string) error {
	files := []row{
		{"report", filepath.Join(dir, runReport, "index.html")},
		{"coverage", filepath.Join(dir, runCoverage, "index.html")},
		{"log", filepath.Join(dir, "log.txt")},
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	report, kept := false, false
	for _, f := range files {
		if !hurl.FileExists(f.value) {
			continue
		}
		fmt.Fprintf(tw, "%s\t%s\n", f.name, f.value)
		report = report || f.name == "report"
		kept = true
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	switch {
	case !kept && !r.Status.Final():
		fmt.Fprintln(w, "no files yet: the report and the coverage report "+
			"are kept when the run ends")
	case !kept:
		fmt.Fprintln(w, "no report, coverage report or log is kept for "+
			"this run")
	case report && r.Stand == "":
		fmt.Fprintln(w, "the report may hold earlier runs too: without "+
			".stend/stend.yaml hurl adds each run to the report/ of the "+
			"project")
	}
	return nil
}
