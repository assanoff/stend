package cli

// stend logs, exec and open: they work on a stand of the project of the
// working directory that is up, through the driver, as compose would with
// the project and the files of the stand. The services of a stand that is
// up are looked up here, for them and for stend suite and stend run.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/term"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/hurl"
)

// logsCommand is `stend logs`.
type logsCommand struct {
	Name   string `long:"name" value-name:"NAME" description:"the log of the copy of the stand named NAME"`
	Follow bool   `short:"f" long:"follow" description:"keep printing new lines until Ctrl-C"`
	Tail   int    `short:"n" long:"tail" value-name:"N" description:"only the last N lines of each container; 0 prints all of them"`
	Args   struct {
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
// until Ctrl-C.
func (c *logsCommand) run(ctx context.Context, s *stands) error {
	if c.Tail < 0 {
		return fmt.Errorf("--tail %d: want a number of lines, or 0 for all "+
			"of them", c.Tail)
	}
	env, err := s.find(c.Name)
	if err != nil {
		return err
	}
	if _, err := liveServices(ctx, s.driver, env); err != nil {
		return err
	}
	opts := environ.LogsOptions{Follow: c.Follow, Tail: c.Tail}
	return s.driver.Logs(ctx, env, c.Args.Service, s.stdout, opts)
}

// run runs the command in the service; a command that exits with a code
// other than 0 ends stend with that code. It gets a terminal when stend
// runs in one, as compose exec gives it.
func (c *execCommand) run(ctx context.Context, s *stands) error {
	env, err := s.find(c.Name)
	if err != nil {
		return err
	}
	services, err := liveServices(ctx, s.driver, env)
	if err != nil {
		return err
	}
	if _, err := runningService(env, services, c.Args.Service); err != nil {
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
	name, port := m.Stend.Service, m.Stend.Port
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
		name, port = m.App.Service, m.App.Port
	}
	services, err := liveServices(ctx, s.driver, env)
	if err != nil {
		return "", err
	}
	return serviceURL(env, services, name, port)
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

// upHint returns the command that starts the stand env.
func upHint(env *environ.Env) string {
	if env.Name == "" {
		return "stend up"
	}
	return "stend up --name " + env.Name
}

// liveServices returns the services of the stand env that have a container;
// a stand without any is an error that says how to start it.
func liveServices(ctx context.Context, d environ.Driver,
	env *environ.Env) ([]environ.Service, error) {
	services, err := d.Services(ctx, env)
	if err != nil {
		return nil, err
	}
	if len(services) == 0 {
		return nil, fmt.Errorf("the stand %s is not up: %s starts it",
			env.ID(), upHint(env))
	}
	return services, nil
}

// runningService returns the service name of the stand env from its
// services, and an error when it has no container or does not run.
func runningService(env *environ.Env, services []environ.Service,
	name string) (environ.Service, error) {
	i := slices.IndexFunc(services, func(sv environ.Service) bool {
		return sv.Name == name
	})
	switch {
	case i < 0:
		return environ.Service{}, fmt.Errorf("%s of the stand %s has no "+
			"container: %s starts it", name, env.ID(), upHint(env))
	case services[i].State != "running":
		return environ.Service{}, fmt.Errorf("%s of the stand %s is %s: %s "+
			"starts it again", name, env.ID(), serviceState(services[i]),
			upHint(env))
	}
	return services[i], nil
}

// serviceURL returns the URL on this machine of the TCP port of the
// running service name of the stand env, from its services: the port is
// published where Docker put it when the container last started.
func serviceURL(env *environ.Env, services []environ.Service, name string,
	port int) (string, error) {
	sv, err := runningService(env, services, name)
	if err != nil {
		return "", err
	}
	if addr, ok := sv.Addr(port); ok {
		return "http://" + addr, nil
	}
	return "", fmt.Errorf("the port %d of %s of the stand %s is not "+
		"published on this machine: publish it in the compose files",
		port, name, env.ID())
}
