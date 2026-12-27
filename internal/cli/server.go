package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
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
	Addr      string        `long:"addr" env:"STEND_SERVER_ADDR" value-name:"HOST:PORT" default:"127.0.0.1:7070" description:"the address to listen on: a loopback one, since the server has no authentication"`
	Retention time.Duration `long:"retention" value-name:"DURATION" default:"720h" description:"how long the report, coverage report and log of a run are kept after it ends; 0 keeps them"`
	Detach    bool          `short:"d" long:"detach" description:"run in the background: wait until the server answers, print its address and return; its log goes to server.log in stend's home"`
	Log       string        `long:"log" value-name:"FILE" hidden:"true" description:"the file the output of a server of -d goes to, for stend server status"`

	Stop    serverStopCommand    `command:"stop" description:"stop the server of this machine, one of -d or one in a terminal"`
	Status  serverStatusCommand  `command:"status" description:"tell whether the server of this machine runs: its address, process, uptime and log; exit 1 when it does not"`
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
		Addr:      c.Addr,
		Home:      home,
		Retention: c.Retention,
		Environ:   startEnviron,
	}
	// Before anything starts: a server of -d would show the error only in
	// its log.
	if err := cfg.Validate(); err != nil {
		return err
	}
	ctx := context.Background()
	if st, ok := findServer(ctx, home); ok {
		if c.Detach {
			fmt.Printf("stend server: already running at %s, pid %d\n",
				serverURL(st.Addr), st.PID)
			return nil
		}
		return fmt.Errorf("stend server: already running at %s, pid %d: "+
			"stend server stop stops it", serverURL(st.Addr), st.PID)
	}
	if c.Detach {
		st, err := startDetached(ctx, home, c.args(c.Addr))
		if err != nil {
			return err
		}
		printStarted(st)
		return nil
	}
	return c.serve(ctx, cfg)
}

// serve runs the server of cfg in this process until SIGINT or SIGTERM,
// and records it in server.json of the home once it answers.
func (c *serverCommand) serve(ctx context.Context, cfg server.Config) error {
	// The JSON log on stdout, as the sidecar's: skit's closer logs to
	// the default logger.
	log := newSkitLogger("info")
	slog.SetDefault(log)
	cfg.Logger = log
	var recording sync.WaitGroup
	defer recording.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s, err := server.New(ctx, cfg)
	if err != nil {
		return err
	}
	addr := s.Addr().String()
	st := &serverState{
		Addr: addr, PID: os.Getpid(), Args: c.args(addr),
		Started: time.Now(), Log: c.Log,
	}
	recording.Go(func() { recordServer(ctx, cfg.Home, st, log) })
	return s.Run(ctx)
}

// args returns the command line of stend that starts this server again
// at addr, with its flags but -d and --log.
func (c *serverCommand) args(addr string) []string {
	return []string{"server", "--addr", addr, "--retention", c.Retention.String()}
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
	st, ok, err := stopServer(context.Background(), home)
	if err != nil {
		return err
	}
	if !ok {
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
	st, ok := findServer(context.Background(), home)
	if !ok {
		fmt.Println("stend server: not running")
		return exitCode(1)
	}
	fmt.Printf("stend server: running at %s, pid %d, up %s\n",
		serverURL(st.Addr), st.PID,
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
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("stend server: no server to restart: " +
			"stend server -d starts one")
	}
	if err != nil {
		return fmt.Errorf("stend server: read the last server: %w; "+
			"stend server -d starts one", err)
	}
	ctx := context.Background()
	if _, _, err := stopServer(ctx, home); err != nil {
		return err
	}
	st, err := startDetached(ctx, home, withoutAgent(last.Args))
	if err != nil {
		return err
	}
	printStarted(st)
	return nil
}

// withoutAgent returns args, the command line of a server, without the flags
// of the agent, which a server of stend v0.7 may have recorded in
// server.json: --agent --workers N --hold-on-failure D.
func withoutAgent(args []string) []string {
	if i := slices.Index(args, "--agent"); i >= 0 {
		return args[:i]
	}
	return args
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
