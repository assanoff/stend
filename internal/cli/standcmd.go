package cli

// stend logs, exec, restart and open: they work on a stand of the project of
// the working directory that is up, through the driver, as compose would
// with the project and the files of the stand. They, stend suite and stend
// run find the services of a stand that is up through internal/stand.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/term"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/stand"
)

// logsCommand is `stend logs`.
type logsCommand struct {
	Name   string `long:"name" value-name:"NAME" description:"the log of the copy of the stand named NAME"`
	Follow bool   `short:"f" long:"follow" description:"keep printing new lines until Ctrl-C"`
	Tail   int    `short:"n" long:"tail" value-name:"N" description:"only the last N lines of each container; 0 prints all of them"`
	// Grep keeps its quotes: go-flags would take "level":"error" for a
	// quoted string.
	Grep string `long:"grep" unquote:"false" value-name:"PATTERN" description:"only the lines that match PATTERN, a regular expression (RE2), of those --tail leaves; default: every line"`
	Args struct {
		Service string `positional-arg-name:"SERVICE" description:"the service; default: all of them"`
	} `positional-args:"yes"`
}

// execCommand is `stend exec`.
type execCommand struct {
	Name string `long:"name" value-name:"NAME" description:"run it in the copy of the stand named NAME"`
	Args struct {
		Service string   `positional-arg-name:"SERVICE" description:"the service to run the command in"`
		Cmd     []string `positional-arg-name:"CMD" required:"yes" description:"the command and its arguments, after -- when they have options"`
	} `positional-args:"yes" required:"yes"`
}

// restartCommand is `stend restart`.
type restartCommand struct {
	Name string `long:"name" value-name:"NAME" description:"in the copy of the stand named NAME"`
	Args struct {
		Service string `positional-arg-name:"SERVICE" description:"the service to restart; default: the application, app.service of the manifest"`
	} `positional-args:"yes"`
}

// openCommand is `stend open`.
type openCommand struct {
	Name string `long:"name" value-name:"NAME" description:"of the copy of the stand named NAME"`
	Args struct {
		What string `positional-arg-name:"app|report|coverage" description:"the application, the latest report or the coverage report; default: the UI of the sidecar"`
	} `positional-args:"yes"`
}

func (c *logsCommand) Execute(args []string) error {
	if err := noMore("logs", args); err != nil {
		return err
	}
	return runStands(c.run)
}

func (c *execCommand) Execute(_ []string) error {
	return runStands(c.run)
}

func (c *restartCommand) Execute(args []string) error {
	if err := noMore("restart", args); err != nil {
		return err
	}
	return runStands(c.run)
}

func (c *openCommand) Execute(args []string) error {
	if err := noMore("open", args); err != nil {
		return err
	}
	return runStands(c.run)
}

// noMore returns an error for the arguments args that the command cmd
// does not take.
func noMore(cmd string, args []string) error {
	if len(args) == 0 {
		return nil
	}
	return fmt.Errorf("%s: too many arguments: %s", cmd,
		strings.Join(args, " "))
}

// run prints the log of the stand, of one service or of all; with --follow
// until Ctrl-C, with --grep only the lines that match.
func (c *logsCommand) run(ctx context.Context, s *stands) error {
	if c.Tail < 0 {
		return fmt.Errorf("--tail %d: want a number of lines, or 0 for all "+
			"of them", c.Tail)
	}
	re, err := regexp.Compile(c.Grep)
	if err != nil {
		return fmt.Errorf("--grep %q: %w", c.Grep, err)
	}
	env, err := s.find(c.Name)
	if err != nil {
		return err
	}
	if _, err := stand.LiveServices(ctx, s.driver, env); err != nil {
		return err
	}
	opts := environ.LogsOptions{Follow: c.Follow, Tail: c.Tail}
	if c.Grep == "" {
		return s.driver.Logs(ctx, env, c.Args.Service, s.stdout, opts)
	}
	f := &lineFilter{w: s.stdout, re: re}
	err = s.driver.Logs(ctx, env, c.Args.Service, f, opts)
	return errors.Join(err, f.Close())
}

// run runs the command in the service; a command that exits with a code
// other than 0 ends stend with that code. It gets a terminal when stend
// runs in one, as compose exec gives it.
func (c *execCommand) run(ctx context.Context, s *stands) error {
	env, err := s.find(c.Name)
	if err != nil {
		return err
	}
	services, err := stand.LiveServices(ctx, s.driver, env)
	if err != nil {
		return err
	}
	_, err = stand.RunningService(env, services, c.Args.Service)
	if err != nil {
		return err
	}
	stdio := environ.Stdio{Stdin: s.stdin, Stdout: s.stdout, Stderr: s.stderr,
		TTY: isTerminal(s.stdin) && isTerminal(s.stdout)}
	code, err := s.driver.Exec(ctx, env, c.Args.Service, c.Args.Cmd, stdio)
	if err != nil {
		return err
	}
	if code != 0 {
		return exitCode(code)
	}
	return nil
}

// run restarts the container of the service, waits until it is ready and
// prints the addresses of the stand: a published port may have changed.
func (c *restartCommand) run(ctx context.Context, s *stands) error {
	env, err := s.find(c.Name)
	if err != nil {
		return err
	}
	service := cmp.Or(c.Args.Service, env.Manifest.App.Service)
	services, err := stand.LiveServices(ctx, s.driver, env)
	if err != nil {
		return err
	}
	if _, err := stand.RunningService(env, services, service); err != nil {
		return err
	}
	if err := s.driver.RestartContainer(ctx, env, service); err != nil {
		return err
	}
	if services, err = s.driver.Services(ctx, env); err != nil {
		return err
	}
	printStand(s.stdout, env.ID()+": "+service+" is restarted", env.Manifest,
		services)
	return nil
}

// isTerminal tells whether the stream v is a terminal: a file whose
// descriptor terminalFd takes for one. /dev/null, a character device too,
// is not.
func isTerminal(v any) bool {
	f, ok := v.(*os.File)
	return ok && f != nil && terminalFd(int(f.Fd()))
}

// terminalFd tells whether the file descriptor fd is a terminal; a variable
// for the tests.
var terminalFd = term.IsTerminal

// run opens the UI, the application or a report of the stand in a browser.
// The address of a service is looked up now: an ephemeral port changes
// when its container starts again.
func (c *openCommand) run(ctx context.Context, s *stands) error {
	switch c.Args.What {
	case "", "app", "report", "coverage":
	default:
		return fmt.Errorf("open %s: want app, report or coverage, or nothing "+
			"for the UI", c.Args.What)
	}
	env, err := s.find(c.Name)
	if err != nil {
		return err
	}
	url, err := c.url(ctx, s, env)
	if err != nil {
		return err
	}
	fmt.Fprintf(s.stdout, "Opening %s\n", url)
	return s.browse(url)
}

// url returns the URL of what to open of the stand env, or the path of a
// report.
func (c *openCommand) url(ctx context.Context, s *stands,
	env *environ.Env) (string, error) {
	m := env.Manifest
	switch c.Args.What {
	case "report":
		suite := "stend suite --report"
		if env.Name != "" {
			suite += " --name " + env.Name
		}
		return filePath(env, "the report", filepath.Join(env.ReportDir(),
			"index.html"), suite+" writes it")
	case "coverage":
		return filePath(env, "the coverage report", filepath.Join(
			env.CoverReportDir(), "index.html"),
			"stend suite writes it when the manifest has coverage")
	case "app":
		services, err := stand.LiveServices(ctx, s.driver, env)
		if err != nil {
			return "", err
		}
		return stand.ServiceURL(env, services, m.App.Service, m.App.Port)
	}
	return stand.SidecarURL(ctx, s.driver, env)
}

// filePath returns the file path of the stand env, what it is, and an
// error that says how to get it when it is not there. The browser gets the
// path itself, not a file:// URL, as stend report open gives it.
func filePath(env *environ.Env, what, path, how string) (string, error) {
	if !hurl.FileExists(path) {
		return "", fmt.Errorf("%s of the stand %s is not there: %s (%s)",
			what, env.ID(), path, how)
	}
	return path, nil
}
