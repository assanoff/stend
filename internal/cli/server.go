package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/assanoff/stend/internal/manifest"
	"github.com/assanoff/stend/internal/server"
)

// serverCommand is `stend server`: the server of this machine, which shows
// the history of its runs in a browser. It is not `stend serve`, the
// sidecar of a stand. It runs in the terminal; with -d in the background.
// Either way stend server stop, status and restart reach it from any
// directory.
type serverCommand struct {
	Addr          string        `long:"addr" env:"STEND_SERVER_ADDR" value-name:"HOST:PORT" default:"127.0.0.1:7070" description:"the address to listen on: a loopback one, since the server has no authentication"`
	Agent         bool          `long:"agent" description:"also execute the queue: run the queued runs on the stands of their projects, bringing a stand up when it is not"`
	Workers       int           `long:"workers" value-name:"N" default:"2" description:"with --agent: how many runs go at once, each on a stand of its own"`
	HoldOnFailure time.Duration `long:"hold-on-failure" value-name:"DURATION" default:"30m" description:"with --agent: how long a failed run holds its stand, so that the agent runs nothing there; 0 holds none"`
	Retention     time.Duration `long:"retention" value-name:"DURATION" default:"720h" description:"how long the report, coverage report and log of a run are kept after it ends; 0 keeps them"`
	Detach        bool          `short:"d" long:"detach" description:"run in the background: wait until the server answers, print its address and return; its log goes to server.log in stend's home"`
	Log           string        `long:"log" value-name:"FILE" hidden:"true" description:"the file the output of a server of -d goes to, for stend server status"`

	Stop    serverStopCommand    `command:"stop" description:"stop the server of this machine, one of -d or one in a terminal"`
	Status  serverStatusCommand  `command:"status" description:"tell whether the server of this machine runs: its address, process, agent, uptime and log; exit 1 when it does not"`
	Restart serverRestartCommand `command:"restart" description:"stop the server of this machine and start it in the background with the flags and address it had"`
}

func (c *serverCommand) Execute(args []string) error {
	if err := noMore("server", args); err != nil {
		return err
	}
	home, err := serverHome()
	if err != nil {
		return err
	}
	cfg := server.Config{
		Addr:          c.Addr,
		Home:          home,
		Retention:     c.Retention,
		Agent:         c.Agent,
		Workers:       c.Workers,
		HoldOnFailure: c.HoldOnFailure,
		Environ:       startEnviron,
	}
	// Before anything starts: a server of -d would show the error only in
	// its log.
	if err := cfg.Validate(); err != nil {
		return err
	}
	if st, _, ok := findServer(home); ok {
		if c.Detach {
			fmt.Printf("stend server: already running at %s, pid %d\n",
				serverURL(st.Addr), st.PID)
			return nil
		}
		return fmt.Errorf("stend server: already running at %s, pid %d: "+
			"stend server stop stops it", serverURL(st.Addr), st.PID)
	}
	if c.Detach {
		st, err := startDetached(home, c.args(c.Addr))
		if err != nil {
			return err
		}
		printStarted(st)
		return nil
	}
	return c.serve(cfg)
}

// serve runs the server of cfg in this process until SIGINT or SIGTERM,
// and records it in server.json of the home once it answers.
func (c *serverCommand) serve(cfg server.Config) error {
	// The JSON log on stdout, as the sidecar's: skit's closer logs to
	// the default logger.
	log := newSkitLogger("info")
	slog.SetDefault(log)
	cfg.Logger = log
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := server.New(ctx, cfg)
	if err != nil {
		return err
	}
	addr := s.Addr().String()
	st := &serverState{Addr: addr, PID: os.Getpid(), Args: c.args(addr),
		Started: time.Now(), Log: c.Log}
	go recordServer(ctx, cfg.Home, st, log)
	return s.Run(ctx)
}

// args returns the command line of stend that starts this server again
// at addr, with its flags but -d and --log.
func (c *serverCommand) args(addr string) []string {
	args := []string{"server", "--addr", addr,
		"--retention", c.Retention.String()}
	if c.Agent {
		args = append(args, "--agent", "--workers", strconv.Itoa(c.Workers),
			"--hold-on-failure", c.HoldOnFailure.String())
	}
	return args
}

// serverStopCommand is `stend server stop`.
type serverStopCommand struct{}

func (c *serverStopCommand) Execute(args []string) error {
	if err := noMore("server stop", args); err != nil {
		return err
	}
	home, err := serverHome()
	if err != nil {
		return err
	}
	st, err := stopServer(home)
	if err != nil {
		return err
	}
	if st == nil {
		fmt.Println("stend server: not running")
		return nil
	}
	fmt.Printf("stend server: stopped, pid %d\n", st.PID)
	return nil
}

// serverStatusCommand is `stend server status`.
type serverStatusCommand struct{}

func (c *serverStatusCommand) Execute(args []string) error {
	if err := noMore("server status", args); err != nil {
		return err
	}
	home, err := serverHome()
	if err != nil {
		return err
	}
	st, h, ok := findServer(home)
	if !ok {
		fmt.Println("stend server: not running")
		return exitCode(1)
	}
	agent := "off"
	if h.Agent {
		agent = "on"
	}
	fmt.Printf("stend server: running at %s, pid %d, agent %s, up %s\n",
		serverURL(st.Addr), st.PID, agent,
		time.Since(st.Started).Round(time.Second))
	if st.Log != "" {
		fmt.Printf("log: %s\n", st.Log)
	}
	return nil
}

// serverRestartCommand is `stend server restart`.
type serverRestartCommand struct{}

func (c *serverRestartCommand) Execute(args []string) error {
	if err := noMore("server restart", args); err != nil {
		return err
	}
	home, err := serverHome()
	if err != nil {
		return err
	}
	// The flags and address of the last server, so that the open pages
	// keep working: of a server that runs, was stopped or died.
	last, err := readState(home)
	if err != nil {
		return errors.New("stend server: no server to restart: " +
			"stend server -d starts one")
	}
	if _, err := stopServer(home); err != nil {
		return err
	}
	st, err := startDetached(home, last.Args)
	if err != nil {
		return err
	}
	printStarted(st)
	return nil
}

// serverHome returns stend's home directory, absolute: the server lives
// long, and a relative STEND_HOME means where it started.
func serverHome() (string, error) {
	home, err := manifest.Home()
	if err != nil {
		return "", err
	}
	return filepath.Abs(home)
}

// printStarted prints where the server of st, started in the background,
// answers and where its log is.
func printStarted(st *serverState) {
	fmt.Printf("stend server: running at %s, pid %d\nlog: %s\n",
		serverURL(st.Addr), st.PID, st.Log)
}

// serverURL returns the URL of the pages of a server at addr.
func serverURL(addr string) string { return "http://" + addr + "/" }
