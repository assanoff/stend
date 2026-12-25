package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	skconfig "github.com/assanoff/skit/config"
	"github.com/jessevdk/go-flags"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
)

// standCmdStands returns stands in a new project with the manifest minimal
// whose stands up has the services by ID, default and copy b alike.
func standCmdStands(t *testing.T,
	services []environ.Service) (*stands, *fakeDriver, string,
	*bytes.Buffer) {
	t.Helper()
	root := t.TempDir()
	writeProject(t, root, map[string]string{".stend/stend.yaml": minimal})
	d := &fakeDriver{services: map[string][]environ.Service{
		"stend-orders-api": services, "stend-orders-api_b": services}}
	s, out, _ := testStands(t, root, d)
	return s, d, root, out
}

// exited returns services with the state of name changed to exited (1).
func exited(services []environ.Service, name string) []environ.Service {
	services = slices.Clone(services)
	for i := range services {
		if services[i].Name == name {
			services[i].State, services[i].ExitCode = "exited", 1
		}
	}
	return services
}

func TestLogs(t *testing.T) {
	tests := []struct {
		name    string
		cmd     logsCommand
		service string
		calls   []string
		out     string
	}{
		{
			name:  "all services",
			calls: []string{"Services stend-orders-api", "Logs stend-orders-api"},
			out:   "app-1  | ready\n",
		},
		{
			name:    "one service of a copy, followed",
			cmd:     logsCommand{Name: "b", Follow: true, Tail: 5},
			service: "postgres",
			calls: []string{"Services stend-orders-api_b",
				"Logs stend-orders-api_b postgres follow tail=5"},
			out: "postgres-1  | ready\n",
		},
		{
			name: "lines that match",
			cmd:  logsCommand{Grep: `^app-\d+ .*ready$`, Follow: true},
			calls: []string{"Services stend-orders-api",
				"Logs stend-orders-api follow"},
			out: "app-1  | ready\n",
		},
		{
			name:  "no line matches",
			cmd:   logsCommand{Grep: `"level":"error"`},
			calls: []string{"Services stend-orders-api", "Logs stend-orders-api"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, d, _, out := standCmdStands(t, upServices)
			tt.cmd.Args.Service = tt.service
			if err := tt.cmd.run(context.Background(), s); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(d.calls, tt.calls) {
				t.Errorf("calls %q, want %q", d.calls, tt.calls)
			}
			if out.String() != tt.out {
				t.Errorf("output %q, want %q", out, tt.out)
			}
		})
	}
}

func TestLogs_Errors(t *testing.T) {
	boom := errors.New("boom")
	foreign := &compose.ForeignError{ID: "stend-orders-api", Dir: "/elsewhere"}
	tests := []struct {
		name     string
		cmd      logsCommand
		services []environ.Service
		errs     map[string]error
		want     string
		calls    []string
	}{
		{name: "negative tail", cmd: logsCommand{Tail: -1},
			want: "--tail -1: want a number of lines"},
		{name: "bad pattern", cmd: logsCommand{Grep: "a("},
			want: `--grep "a(": error parsing regexp: missing closing )`},
		{name: "bad name", cmd: logsCommand{Name: "B"}, want: `--name "B"`},
		{
			name:  "not up",
			want:  "the stand stend-orders-api is not up: stend up starts it",
			calls: []string{"Services stend-orders-api"},
		},
		{
			name: "another checkout", services: upServices,
			errs:  map[string]error{"Services": foreign},
			want:  "the stand stend-orders-api belongs to /elsewhere",
			calls: []string{"Services stend-orders-api"},
		},
		{
			name: "logs fail", services: upServices,
			errs:  map[string]error{"Logs": boom},
			want:  "boom",
			calls: []string{"Services stend-orders-api", "Logs stend-orders-api"},
		},
		{
			name: "logs fail with a pattern", services: upServices,
			cmd:   logsCommand{Grep: "ready"},
			errs:  map[string]error{"Logs": boom},
			want:  "boom",
			calls: []string{"Services stend-orders-api", "Logs stend-orders-api"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, d, _, out := standCmdStands(t, tt.services)
			d.errs = tt.errs
			err := tt.cmd.run(context.Background(), s)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if !slices.Equal(d.calls, tt.calls) {
				t.Errorf("calls %q, want %q", d.calls, tt.calls)
			}
			if out.Len() != 0 {
				t.Errorf("output %q", out)
			}
		})
	}
}

// TestStandCmds_MissingManifest runs logs, exec, restart and open outside a
// project.
func TestStandCmds_MissingManifest(t *testing.T) {
	cmds := map[string]func(context.Context, *stands) error{
		"logs":    (&logsCommand{}).run,
		"exec":    (&execCommand{}).run,
		"restart": (&restartCommand{}).run,
		"open":    (&openCommand{}).run,
	}
	for name, run := range cmds {
		d := &fakeDriver{}
		s, _, _ := testStands(t, t.TempDir(), d)
		err := run(context.Background(), s)
		if err == nil || !strings.Contains(err.Error(), "stend init writes one") {
			t.Errorf("%s: err = %v", name, err)
		}
		if len(d.calls) != 0 {
			t.Errorf("%s: calls %q", name, d.calls)
		}
	}
}

// execCmd returns stend exec of cmd in service, in the copy name.
func execCmd(name, service string, cmd ...string) *execCommand {
	c := &execCommand{Name: name}
	c.Args.Service, c.Args.Cmd = service, cmd
	return c
}

func TestExec(t *testing.T) {
	tests := []struct {
		name string
		cmd  *execCommand
		code int
		call string
	}{
		{"exits 0", execCmd("", "app", "true"), 0, "Exec stend-orders-api app true"},
		{"exit code", execCmd("", "app", "sh", "-c", "exit 3"), 3,
			"Exec stend-orders-api app sh -c exit 3"},
		{"copy", execCmd("b", "postgres", "psql", "-c", "select 1"), 0,
			"Exec stend-orders-api_b postgres psql -c select 1"},
		{"not found in the container", execCmd("", "app", "nope"), 127,
			"Exec stend-orders-api app nope"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, d, _, out := standCmdStands(t, upServices)
			s.stdin = strings.NewReader("input")
			var got environ.Stdio
			d.exec = func(_ string, _ []string, stdio environ.Stdio) int {
				got = stdio
				fmt.Fprint(stdio.Stdout, "output")
				return tt.code
			}
			err := tt.cmd.run(context.Background(), s)
			var code exitCode
			switch {
			case tt.code == 0 && err != nil:
				t.Fatalf("err = %v", err)
			case tt.code != 0 && (!errors.As(err, &code) ||
				int(code) != tt.code):
				t.Fatalf("err = %v, want exit code %d", err, tt.code)
			}
			id := strings.Fields(tt.call)[1]
			want := []string{"Services " + id, tt.call}
			if !slices.Equal(d.calls, want) {
				t.Errorf("calls %q, want %q", d.calls, want)
			}
			if got.Stdin != s.stdin || got.Stdout != s.stdout ||
				got.Stderr != s.stderr || got.TTY {
				t.Errorf("stdio %+v: want the streams of stend, no terminal",
					got)
			}
			if out.String() != "output" {
				t.Errorf("output %q", out)
			}
		})
	}
}

// TestExec_TTY gives the command a terminal when stend reads and writes
// one: a character device, as /dev/null is.
func TestExec_TTY(t *testing.T) {
	in, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	devOut, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devOut.Close()
	tests := []struct {
		name     string
		in       io.Reader
		out      io.Writer
		terminal bool // what terminalFd says of every file
		tty      bool
	}{
		{"terminal", in, devOut, true, true},
		{"/dev/null", in, devOut, false, false},
		{"input from a pipe", strings.NewReader(""), devOut, true, false},
		{"output to a file", in, &bytes.Buffer{}, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			terminal(t, tt.terminal)
			s, d, _, _ := standCmdStands(t, upServices)
			s.stdin, s.stdout = tt.in, tt.out
			var tty bool
			d.exec = func(_ string, _ []string, stdio environ.Stdio) int {
				tty = stdio.TTY
				return 0
			}
			if err := execCmd("", "app", "sh").run(context.Background(),
				s); err != nil {
				t.Fatal(err)
			}
			if tty != tt.tty {
				t.Errorf("TTY = %v, want %v", tty, tt.tty)
			}
		})
	}
}

func TestExec_Errors(t *testing.T) {
	foreign := &compose.ForeignError{ID: "stend-orders-api", Dir: "/elsewhere"}
	notRunning := fmt.Errorf("app of the stand stend-orders-api is %w",
		environ.ErrNotRunning)
	tests := []struct {
		name     string
		cmd      *execCommand
		services []environ.Service
		errs     map[string]error
		want     string
		calls    []string
	}{
		{name: "bad name", cmd: execCmd("B", "app", "true"),
			want: `--name "B"`},
		{
			name: "not up", cmd: execCmd("b", "app", "true"),
			want: "the stand stend-orders-api_b is not up: stend up --name b " +
				"starts it",
			calls: []string{"Services stend-orders-api_b"},
		},
		{
			name: "no such service", cmd: execCmd("", "db", "true"),
			services: upServices,
			want: "db of the stand stend-orders-api has no container: stend up " +
				"starts it",
			calls: []string{"Services stend-orders-api"},
		},
		{
			name: "service exited", cmd: execCmd("", "app", "true"),
			services: exited(upServices, "app"),
			want: "app of the stand stend-orders-api is exited (1): stend up " +
				"starts it again",
			calls: []string{"Services stend-orders-api"},
		},
		{
			name: "another checkout", cmd: execCmd("", "app", "true"),
			services: upServices,
			errs:     map[string]error{"Services": foreign},
			want:     "the stand stend-orders-api belongs to /elsewhere",
			calls:    []string{"Services stend-orders-api"},
		},
		{
			name: "stopped meanwhile", cmd: execCmd("", "app", "true"),
			services: upServices,
			errs:     map[string]error{"Exec": notRunning},
			want:     "app of the stand stend-orders-api is not running",
			calls: []string{"Services stend-orders-api",
				"Exec stend-orders-api app true"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, d, _, _ := standCmdStands(t, tt.services)
			d.errs = tt.errs
			err := tt.cmd.run(context.Background(), s)
			var code exitCode
			if errors.As(err, &code) {
				t.Fatalf("err = exit code %d, want an error", code)
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if !slices.Equal(d.calls, tt.calls) {
				t.Errorf("calls %q, want %q", d.calls, tt.calls)
			}
		})
	}
}

// restartCmd returns stend restart of service, in the copy name.
func restartCmd(name, service string) *restartCommand {
	c := &restartCommand{Name: name}
	c.Args.Service = service
	return c
}

// TestRestart restarts the application or the service named, and prints the
// addresses as they are after it: Docker gave the application a new port.
func TestRestart(t *testing.T) {
	tests := []struct {
		name        string
		cmd         *restartCommand
		id, service string
	}{
		{"the application", restartCmd("", ""), "stend-orders-api", "app"},
		{"a service of a copy", restartCmd("b", "postgres"),
			"stend-orders-api_b", "postgres"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, d, _, out := standCmdStands(t, upServices)
			d.hook = func(method string, _ []string) {
				if method != "RestartContainer" {
					return
				}
				after := slices.Clone(upServices)
				after[0].Ports = []environ.Port{{Target: 8080,
					Protocol: "tcp", Addr: "127.0.0.1:50001"}}
				d.services[tt.id] = after
			}
			if err := tt.cmd.run(t.Context(), s); err != nil {
				t.Fatal(err)
			}
			calls := []string{"Services " + tt.id,
				"RestartContainer " + tt.id + " " + tt.service,
				"Services " + tt.id}
			if !slices.Equal(d.calls, calls) {
				t.Errorf("calls %q, want %q", d.calls, calls)
			}
			want := tt.id + ": " + tt.service + " is restarted\n" +
				"  UI        http://127.0.0.1:49153\n" +
				"  app       http://127.0.0.1:50001\n" +
				"  postgres  127.0.0.1:49155 (5432)\n"
			if out.String() != want {
				t.Errorf("output:\n%s\nwant:\n%s", out, want)
			}
		})
	}
}

func TestRestart_Errors(t *testing.T) {
	tests := []struct {
		name     string
		cmd      *restartCommand
		services []environ.Service
		errs     map[string]error
		want     string
		calls    []string
	}{
		{name: "bad name", cmd: restartCmd("B", ""), want: `--name "B"`},
		{
			name: "not up", cmd: restartCmd("", ""),
			want:  "the stand stend-orders-api is not up: stend up starts it",
			calls: []string{"Services stend-orders-api"},
		},
		{
			name: "no such service", cmd: restartCmd("", "db"),
			services: upServices,
			want: "db of the stand stend-orders-api has no container: stend " +
				"up starts it",
			calls: []string{"Services stend-orders-api"},
		},
		{
			name: "exited", cmd: restartCmd("", ""),
			services: exited(upServices, "app"),
			want: "app of the stand stend-orders-api is exited (1): stend up " +
				"starts it again",
			calls: []string{"Services stend-orders-api"},
		},
		{
			name: "not ready", cmd: restartCmd("", ""), services: upServices,
			errs: map[string]error{
				"RestartContainer": errors.New("app is not ready")},
			want: "app is not ready",
			calls: []string{"Services stend-orders-api",
				"RestartContainer stend-orders-api app"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, d, _, out := standCmdStands(t, tt.services)
			d.errs = tt.errs
			err := tt.cmd.run(t.Context(), s)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if !slices.Equal(d.calls, tt.calls) {
				t.Errorf("calls %q, want %q", d.calls, tt.calls)
			}
			if out.Len() != 0 {
				t.Errorf("output %q", out)
			}
		})
	}
}

// openCmd returns stend open of what, in the copy name.
func openCmd(name, what string) *openCommand {
	c := &openCommand{Name: name}
	c.Args.What = what
	return c
}

// fakeBrowser records the URLs and paths stend opens, in place of a
// browser.
type fakeBrowser struct {
	urls []string
	err  error
}

func (b *fakeBrowser) open(url string) error {
	b.urls = append(b.urls, url)
	return b.err
}

func TestOpen(t *testing.T) {
	tests := []struct {
		name  string
		cmd   *openCommand
		url   string // the root of the project is {root}
		calls []string
	}{
		{"UI", openCmd("", ""), "http://127.0.0.1:49153",
			[]string{"Services stend-orders-api"}},
		{"application", openCmd("", "app"), "http://127.0.0.1:49154",
			[]string{"Services stend-orders-api"}},
		{"UI of a copy", openCmd("b", ""), "http://127.0.0.1:49153",
			[]string{"Services stend-orders-api_b"}},
		{"report", openCmd("", "report"),
			"{root}/.stend/state/report/index.html", nil},
		{"coverage", openCmd("", "coverage"),
			"{root}/.stend/state/report/coverage/index.html", nil},
		{"report of a copy", openCmd("b", "report"),
			"{root}/.stend/state/envs/b/report/index.html", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, d, root, out := standCmdStands(t, upServices)
			writeProject(t, root, map[string]string{
				".stend/state/report/index.html":            "",
				".stend/state/report/coverage/index.html":   "",
				".stend/state/envs/b/report/index.html":     "",
				".stend/state/envs/b/report/coverage/.keep": "",
			})
			b := &fakeBrowser{}
			s.browse = b.open
			if err := tt.cmd.run(context.Background(), s); err != nil {
				t.Fatal(err)
			}
			url := strings.ReplaceAll(tt.url, "{root}", root)
			if !slices.Equal(b.urls, []string{url}) {
				t.Errorf("opened %q, want %q", b.urls, url)
			}
			if want := "Opening " + url + "\n"; out.String() != want {
				t.Errorf("output %q, want %q", out, want)
			}
			if !slices.Equal(d.calls, tt.calls) {
				t.Errorf("calls %q, want %q", d.calls, tt.calls)
			}
		})
	}
}

// TestOpen_Restarted looks the address up when open is called: the port
// of a container that started again is another one.
func TestOpen_Restarted(t *testing.T) {
	s, d, _, _ := standCmdStands(t, upServices)
	b := &fakeBrowser{}
	s.browse = b.open
	ctx := context.Background()
	if err := openCmd("", "").run(ctx, s); err != nil {
		t.Fatal(err)
	}
	restarted := slices.Clone(upServices)
	restarted[2].Ports = []environ.Port{
		{Target: 8081, Protocol: "tcp", Addr: "127.0.0.1:49999"}}
	d.services["stend-orders-api"] = restarted
	if err := openCmd("", "").run(ctx, s); err != nil {
		t.Fatal(err)
	}
	want := []string{"http://127.0.0.1:49153", "http://127.0.0.1:49999"}
	if !slices.Equal(b.urls, want) {
		t.Errorf("opened %q, want %q", b.urls, want)
	}
}

func TestOpen_Errors(t *testing.T) {
	boom := errors.New("boom")
	noPort := slices.Clone(upServices)
	noPort[0].Ports = nil
	tests := []struct {
		name     string
		cmd      *openCommand
		services []environ.Service
		browse   error
		want     string
		calls    []string
		opened   bool
	}{
		{name: "what", cmd: openCmd("", "ui"),
			want: "open ui: want app, report or coverage, or nothing for " +
				"the UI"},
		{name: "bad name", cmd: openCmd("B", ""), want: `--name "B"`},
		{
			name: "not up", cmd: openCmd("", ""),
			want:  "the stand stend-orders-api is not up: stend up starts it",
			calls: []string{"Services stend-orders-api"},
		},
		{
			name: "sidecar exited", cmd: openCmd("", ""),
			services: exited(upServices, "stend"),
			want: "stend of the stand stend-orders-api is exited (1): stend up " +
				"starts it again",
			calls: []string{"Services stend-orders-api"},
		},
		{
			name: "port not published", cmd: openCmd("", "app"),
			services: noPort,
			want: "the port 8080 of app of the stand stend-orders-api is not " +
				"published on this machine: publish it in the compose files",
			calls: []string{"Services stend-orders-api"},
		},
		{
			name: "no report", cmd: openCmd("b", "report"),
			want: "the report of the stand stend-orders-api_b is not there: " +
				"{root}/.stend/state/envs/b/report/index.html (stend suite " +
				"--report --name b writes it)",
		},
		{
			name: "no coverage report", cmd: openCmd("", "coverage"),
			want: "the coverage report of the stand stend-orders-api is not " +
				"there: {root}/.stend/state/report/coverage/index.html " +
				"(stend suite writes it when the manifest has coverage)",
		},
		{
			name: "no browser", cmd: openCmd("", ""), services: upServices,
			browse: boom, want: "boom", opened: true,
			calls: []string{"Services stend-orders-api"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, d, root, _ := standCmdStands(t, tt.services)
			b := &fakeBrowser{err: tt.browse}
			s.browse = b.open
			err := tt.cmd.run(context.Background(), s)
			want := strings.ReplaceAll(tt.want, "{root}", root)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want %q", err, want)
			}
			if !slices.Equal(d.calls, tt.calls) {
				t.Errorf("calls %q, want %q", d.calls, tt.calls)
			}
			if opened := len(b.urls) > 0; opened != tt.opened {
				t.Errorf("opened %q", b.urls)
			}
		})
	}
}

// terminal makes terminalFd say is of every file, for the test.
func terminal(t *testing.T, is bool) {
	t.Helper()
	old := terminalFd
	terminalFd = func(int) bool { return is }
	t.Cleanup(func() { terminalFd = old })
}

func TestIsTerminal(t *testing.T) {
	dev, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	file, err := os.Create(filepath.Join(t.TempDir(), "f"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var none *os.File
	tests := []struct {
		name string
		v    any
		want bool
	}{
		{"nil", nil, false},
		{"nil file", none, false},
		{"buffer", &bytes.Buffer{}, false},
		{"regular file", file, false},
		// a character device, which is no terminal
		{"/dev/null", dev, false},
	}
	for _, tt := range tests {
		if got := isTerminal(tt.v); got != tt.want {
			t.Errorf("%s: isTerminal = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestNoMore(t *testing.T) {
	if err := noMore("logs", nil); err != nil {
		t.Errorf("no arguments: %v", err)
	}
	err := noMore("open", []string{"app", "report"})
	if err == nil || err.Error() != "open: too many arguments: app report" {
		t.Errorf("err = %v", err)
	}
}

// commander is a command that ends with err.
type commander struct{ err error }

func (c commander) Execute([]string) error { return c.err }

// TestCommandHandler keeps the exit code of a program in code, and passes
// every other error on to be printed.
func TestCommandHandler(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name string
		err  error
		want error
		code exitCode
	}{
		{name: "success"},
		{name: "error", err: boom, want: boom},
		{name: "exit code", err: exitCode(3), code: 3},
		{name: "wrapped exit code", err: fmt.Errorf("exec: %w", exitCode(127)),
			code: 127},
	}
	for _, tt := range tests {
		var code exitCode
		handler := commandHandler(&code)
		if err := handler(commander{tt.err}, nil); !errors.Is(err, tt.want) ||
			(tt.want == nil) != (err == nil) {
			t.Errorf("%s: err = %v, want %v", tt.name, err, tt.want)
		}
		if code != tt.code {
			t.Errorf("%s: code = %d, want %d", tt.name, code, tt.code)
		}
	}
	if got := exitCode(2).Error(); got != "exit status 2" {
		t.Errorf("Error() = %q", got)
	}
}

// parseArgs parses args as the command line of stend, without running the
// command: it returns the command chosen and the arguments left to it.
func parseArgs(t *testing.T, args ...string) (flags.Commander, []string,
	error) {
	t.Helper()
	var opts Opts
	p := skconfig.NewParser(&opts)
	p.Options &^= flags.PrintErrors
	var cmd flags.Commander
	var rest []string
	p.CommandHandler = func(c flags.Commander, a []string) error {
		cmd, rest = c, a
		return nil
	}
	_, err := p.ParseArgs(args)
	return cmd, rest, err
}

// TestStandCommands_Parse parses the command lines of logs, exec,
// check, restart, remigrate and open as stend does.
func TestStandCommands_Parse(t *testing.T) {
	t.Setenv("STEND_URL", "")
	logs := &logsCommand{Follow: true, Tail: 5}
	logs.Args.Service = "app"
	logsApp := &logsCommand{}
	logsApp.Args.Service = "app"
	tests := []struct {
		name string
		args []string
		want flags.Commander
		rest []string
		err  string
	}{
		{name: "exec with options after --",
			args: []string{"exec", "--name", "b", "app", "--", "psql", "-c",
				"select 1"},
			want: execCmd("b", "app", "psql", "-c", "select 1")},
		{name: "exec without options",
			args: []string{"exec", "app", "ls", "/"},
			want: execCmd("", "app", "ls", "/")},
		{name: "exec without a command", args: []string{"exec", "app"},
			err: "the required argument `CMD (at least 1 argument)` was " +
				"not provided"},
		{name: "logs", args: []string{"logs", "-f", "-n", "5", "app"},
			want: logs},
		{name: "logs of all", args: []string{"logs"},
			want: &logsCommand{}},
		{name: "logs with two services", args: []string{"logs", "app", "db"},
			want: logsApp, rest: []string{"db"}},
		{name: "logs with a pattern",
			args: []string{"logs", "--grep", `"level":"error"`},
			want: &logsCommand{Grep: `"level":"error"`}},
		{name: "check of other sources",
			args: []string{"check", "--source", "../src"},
			want: &checkCommand{Source: "../src"}},
		{name: "restart", args: []string{"restart"}, want: restartCmd("", "")},
		{name: "restart of a service",
			args: []string{"restart", "--name", "b", "postgres"},
			want: restartCmd("b", "postgres")},
		{name: "remigrate", args: []string{"remigrate", "--name", "b"},
			want: &remigrateCommand{Name: "b"}},
		{name: "open", args: []string{"open", "--name", "b", "report"},
			want: openCmd("b", "report")},
		{name: "open the UI", args: []string{"open"}, want: openCmd("", "")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd, rest, err := parseArgs(t, tt.args...)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(cmd, tt.want) {
				t.Errorf("command %+v, want %+v", cmd, tt.want)
			}
			if !slices.Equal(rest, tt.rest) {
				t.Errorf("arguments left %q, want %q", rest, tt.rest)
			}
		})
	}
}
