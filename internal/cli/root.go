// Package cli is the command line of stend. A command is a struct whose
// go-flags tags declare its flags and arguments; skit config fills it from the
// command line, the environment and ./.env, and calls its Execute.
package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	skitconfig "github.com/assanoff/skit/config"
	"github.com/jessevdk/go-flags"

	"github.com/assanoff/stend/internal/manifest"
)

// Opts are the commands of stend, each with its own flags; the only global
// option is -C.
type Opts struct {
	Dir string `short:"C" value-name:"DIR" description:"run as if stend was started in DIR: the project, ./.env and relative paths are looked up there"`

	Serve    serveCommand    `command:"serve"    description:"start the server of the sidecar of a stand: mocks, SQL, broker, websocket, hurl runner, UI and API"`
	Run      runCommand      `command:"run"      description:"run a .hurl file or directory" long-description:"stend run applies no resets of suite.conf and records nothing in the history. For a run with resets, stend suite --only runs one suite or file on a stand that is up."`
	Suite    suiteCommand    `command:"suite"    description:"run every suite of the project with its resets, matrix and app env" long-description:"--only runs a part of the suites, with their resets, as a full run does. Without .stend/stend.yaml (or with STEND_MANIFEST=0) hurl runs on this machine, the resets go through make and the stend at --url, and the run shows live on its page. With it the suites run inside the stand, --url is an error, STEND_URL is not used, and a stand on which another recorded run is running is refused. Every run is recorded in the history of this machine (~/.stend/, or STEND_HOME), which stend runs and stend server show; STEND_HISTORY=0 turns that off."`
	Test     testCommand     `command:"test"     description:"bring up the stand of the project, or rebuild what changed in one that is up, run every suite in it and print its addresses" long-description:"stend test [DIR] is stend up followed by stend suite in the project in DIR (default: here), found as every command finds it: DIR means the same as -C DIR, and with -C a relative DIR starts there. A stand that is up is built again with the sources (unless --source names others), ports and coverage stend up last gave it, and compose recreates only what changed, so a stale build is never tested; --no-build tests it as it runs. The coverage report, which restarts the application, is built only with --report. --parallel N (or parallel: N in the manifest) spreads the suites over N copies of the stand, which run them side by side and take the memory of N stands; without it there is one stand. --only runs a part of the suites, with their resets, on no more copies than suites. The stand stays up: stend down removes it, and its copies. A project needs .stend/stend.yaml."`
	Mocks    mocksCommand    `command:"mocks"    description:"manage mocks: load|list|reset"`
	DB       dbCommand       `command:"db"       description:"run SQL in the database of the stand through its sidecar: query|exec|truncate|insert|update"`
	Publish  publishCommand  `command:"publish"  description:"publish a message to the broker"`
	Scenario scenarioCommand `command:"scenario" description:"run and convert scenarios, tests written in YAML: run|compile|import"`
	Report   reportCommand   `command:"report"   description:"open the HTML report of the last run: open"`
	Coverage coverageCommand `command:"coverage" description:"show how much of the service the tests cover: report|open"`
	Version  versionCommand  `command:"version"  description:"print the version"`
	Init     initCommand     `command:"init"     description:"write .stend/ of the project here: the manifest of its stand, found out from its compose files, and a smoke test when it has no tests"`
	Check    checkCommand    `command:"check"    description:"check the project (.stend/stend.yaml): its manifest, Docker and compose, the sources and the services the manifest names; prints every problem"`
	Config   configCommand   `command:"config"   description:"print the values of the manifest of the project, each with the file and line it comes from; secrets hidden"`
	Up       upCommand       `command:"up"       description:"build and start the stand of the project (.stend/stend.yaml), wait for its health and print its addresses"`
	Down     downCommand     `command:"down"     description:"stop and remove the stand of the project, with its parallel copies" long-description:"stend down removes the stand of the project, or its copy NAME, and the copies stend test --parallel added to it: default--2, default--3 and so on, or NAME--2. They are found by the state stend keeps in the project; stands of other names stay."`
	PS       psCommand       `command:"ps"       description:"list the stands of the project with their addresses; in a workspace root, of all its projects"`
	Logs     logsCommand     `command:"logs"     description:"print the log of the stand of the project, of all its services or of one"`
	Exec     execCommand     `command:"exec"     description:"run a command in a service of the stand of the project, stend exec SERVICE -- CMD [ARG...], and exit with its exit code"`
	Restart  restartCommand  `command:"restart"  description:"restart the application of the stand of the project, or one of its services, wait until it is ready and print the addresses" long-description:"stend restart stops and starts the container of the service: nothing is built, and the data and the environment of the container stay. Published ports may change. stend up applies changes of the sources and of the compose files."`
	Open     openCommand     `command:"open"     description:"open the UI of the stand of the project in a browser, or its application, its report or its coverage report"`
	Prune    pruneCommand    `command:"prune"    description:"remove the stands of this machine whose project directory is gone, after a yes"`
	Runs     runsCommand     `command:"runs"     description:"show the runs of the history of this machine, which every stend suite records: list|show"`
	Project  projectCommand  `command:"project"  description:"manage the projects of the history, which the pages of stend server show: add|list|rm"`
	Server   serverCommand   `command:"server"   subcommands-optional:"true" description:"start the server of this machine, which shows the history of its runs in a browser at http://127.0.0.1:7070/, in the terminal or with -d in the background; it listens on a loopback address only and has no authentication: stop|status|restart"`

	Remigrate remigrateCommand `command:"remigrate" description:"recreate the database of the stand of the project, the remigrate reset of suite.conf" long-description:"stend remigrate runs the steps of reset.remigrate of .stend/stend.yaml in the services of the stand, which has to be up, as stend suite does before a suite whose reset is remigrate. Without .stend/stend.yaml (or with STEND_MANIFEST=0) it runs make remigrate in the working directory, as stend suite does."`
	Seed      seedCommand      `command:"seed"      description:"load seeds, ready data, into the database of the stand of the project: seeds/NAME.sql in their order" long-description:"stend seed pipes seeds/NAME.sql to the command of reset.seed of .stend/stend.yaml in its service of the stand, which has to be up, as stend suite does after the resets of a suite with seed in suite.conf. It does not reset the database first."`
}

// startEnviron is the environment stend was started with, before it loaded
// ./.env: the stands of a project get it (see environ.Env.Environ), so the
// env files of the manifest are not overridden by ./.env.
var startEnviron []string

// startDir is the directory stend was started in, before -C and the DIR of
// stend test.
var startDir string

// Execute runs the command line of the process and exits with its code (see
// execute).
func Execute() { os.Exit(execute()) }

// execute changes to the directory of -C, loads .env, parses flags/env and
// runs the selected subcommand (the skit config parser calls Execute of the
// active command). It returns the exit code: 0 also for --help, 1 for a parse
// or command error, and of a command that ends with an exitCode that code.
// go-flags prints the errors of the parse and of the command itself.
func execute() int {
	dropServicePort(os.Stderr)
	startEnviron = os.Environ()
	// without it the hints of stend test take the directory it runs in
	startDir, _ = os.Getwd()
	err := chdir(os.Args[1:])
	if err == nil {
		err = loadDotenv(os.Stderr, manifest.ForeignOwner)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var opts Opts
	var code exitCode
	p := skitconfig.NewParser(&opts)
	url := p.Find("suite").FindOptionByLongName("url")
	opts.Suite.urlFlag = func() bool {
		return url.IsSet() && !url.IsSetDefault() // STEND_URL is a default
	}
	p.CommandHandler = commandHandler(&code)
	if _, err := p.Parse(); err != nil {
		if skitconfig.IsHelp(err) {
			return 0
		}
		return 1
	}
	return int(code)
}

// loadDotenv loads ./.env into the environment, without overriding it.
// foreign is manifest.ForeignOwner: the file of another user is passed over
// with a warning, as it could set what stend and the programs it starts do.
// manifest.SafeDirsVar does not count in the file: whoever wrote the
// directory would name it safe.
func loadDotenv(stderr io.Writer, foreign func(string) (string, bool)) error {
	path, err := filepath.Abs(".env")
	if err != nil {
		return nil // no working directory, so no file in it
	}
	if who, ok := foreign(path); ok {
		_, _ = fmt.Fprintf(stderr, "[WARN] %s belongs to %s, not to you or "+
			"root: stend does not load it; add its directory to %s if you "+
			"trust it\n", path, who, manifest.SafeDirsVar)
		return nil
	}
	_, set := os.LookupEnv(manifest.SafeDirsVar)
	if err := skitconfig.LoadDotenv(path); err != nil {
		return err
	}
	if _, now := os.LookupEnv(manifest.SafeDirsVar); set || !now {
		return nil
	}
	_, _ = fmt.Fprintf(stderr, "[WARN] %s of %s is not used: set it in the "+
		"environment stend starts with\n", manifest.SafeDirsVar, path)
	return os.Unsetenv(manifest.SafeDirsVar)
}

// dropServicePort unsets a STEND_PORT that Kubernetes made: for a Service
// named stend it gives every pod of the namespace STEND_PORT=tcp://<ip>:<port>.
// go-flags would refuse it as the number of --port, in every command.
func dropServicePort(stderr io.Writer) {
	v := os.Getenv("STEND_PORT")
	if !strings.HasPrefix(v, "tcp://") {
		return
	}
	_ = os.Unsetenv("STEND_PORT")
	_, _ = fmt.Fprintf(stderr, "[WARN] STEND_PORT=%s is not used: Kubernetes "+
		"sets it for a Service named stend; enableServiceLinks: false in the "+
		"spec of the pod turns that off\n", v)
}

// exitCode is the exit code of a program a command ran for the user, such
// as the one of stend exec: stend exits with it and prints nothing more.
type exitCode int

func (e exitCode) Error() string {
	return "exit status " + strconv.Itoa(int(e))
}

// commandHandler runs a command; an exitCode it ends with goes into code
// instead of being an error to print.
func commandHandler(code *exitCode) func(flags.Commander, []string) error {
	return func(cmd flags.Commander, args []string) error {
		err := cmd.Execute(args)
		if errors.As(err, code) {
			return nil
		}
		return err
	}
}

// chdir changes to the directory -C names in args, then to the DIR of stend
// test, before anything reads the working directory: ./.env is loaded from
// there, and the project and relative paths (also --source) are looked up
// there, as with git -C and make -C. It parses args without running a
// command; their errors are left to the parse that runs it.
func chdir(args []string) error {
	var opts Opts
	p := skitconfig.NewParser(&opts)
	p.Options &^= flags.PrintErrors
	p.CommandHandler = func(flags.Commander, []string) error { return nil }
	if _, err := p.ParseArgs(args); err != nil {
		return nil
	}
	if err := enter("-C", opts.Dir); err != nil {
		return err
	}
	return enter("stend test", opts.Test.Args.Dir)
}

// enter changes to dir, unless it is ""; what names it in the error.
func enter(what, dir string) error {
	if dir == "" {
		return nil
	}
	if err := os.Chdir(dir); err != nil {
		if pe, ok := errors.AsType[*fs.PathError](err); ok {
			err = pe.Err
		}
		return fmt.Errorf("%s %s: %w", what, dir, err)
	}
	return nil
}
