// Package environ describes the environments the tests run against, the
// stands of a project, and the drivers that start, change and remove them.
// compose (internal/environ/compose) is the only driver.
package environ

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/assanoff/stend/internal/manifest"
)

// ManagedLabel marks every service of a stand, with the value "true": prune
// touches nothing without it.
const ManagedLabel = "stend.io/managed"

// DefaultName names the default stand in the state directory. A copy cannot
// take it.
const DefaultName = "default"

// SourceVar is the variable that gives the compose files and the build the
// directory of the application's sources, Env.Source: in a repository of
// tests of many applications a build context such as ${STEND_SOURCE:-.}
// finds them, while relative paths start at the test project. compose.env
// and build.env may set it.
const SourceVar = "STEND_SOURCE"

// ErrNotRunning is a service of a stand that is not running, so that a
// command cannot run in it.
var ErrNotRunning = errors.New("not running")

// ErrForeign is a stand that a driver leaves alone: another project
// directory started it, as another checkout, or it holds containers stend
// did not start. The errors of a driver about such a stand match it with
// errors.Is.
var ErrForeign = errors.New("the stand is not of this directory")

// Env is one environment: a copy of the stand of a project. A project has a
// default stand and any number of named copies, which run side by side.
type Env struct {
	// Manifest is the manifest of the project, its variables expanded.
	Manifest *manifest.Manifest
	// Vars are the variables of the manifest's env files, for the commands
	// stend runs.
	Vars *manifest.Env
	// Name names a copy of the stand; empty for the default stand.
	Name string
	// Source is the directory of the application's sources.
	Source string
	// FixedPorts keeps the published ports of the compose files as written.
	FixedPorts bool
	// Cover builds and runs the application with coverage.
	Cover bool
	// Environ is the environment of the commands stend runs for the stand,
	// docker and the build: the environment stend was started with, before
	// it loaded ./.env. A variable from there would win over the env files
	// of the manifest, as every variable of the environment does. Nil is the
	// environment of this process.
	Environ []string
}

// IDPrefix starts the ID of every stand.
const IDPrefix = "stend-"

// ID returns the name of the stand among all stands of the machine, the
// compose project: stend-<project>, or stend-<project>_<name> for a named
// copy. It is not the name compose gives the same files by hand, the name
// of their directory: a stand never takes over the containers or the
// volumes of a stack started by hand, nor the other way round. A project
// name holds no _, so copy b of project a never meets project a-b.
func (e *Env) ID() string {
	return StandID(e.Manifest.Project, e.Name)
}

// StandID returns the ID of the stand name of project, as Env.ID does:
// stend-<project>, or stend-<project>_<name> for a named copy.
func StandID(project, name string) string {
	if name == "" {
		return IDPrefix + project
	}
	return IDPrefix + project + "_" + name
}

// ParseStandID returns the project and the name of the stand id, as
// StandID builds it; ok is false when id does not start with IDPrefix.
// It checks neither name: an id may only have the form of one.
func ParseStandID(id string) (project, name string, ok bool) {
	rest, ok := strings.CutPrefix(id, IDPrefix)
	if !ok {
		return "", "", false
	}
	project, name, _ = strings.Cut(rest, "_")
	return project, name, true
}

// StateDir returns the directory of the stand's own files on this machine,
// .stend/state/envs/<name>/ of the project, DefaultName for the default
// stand. It holds the generated files, the coverage counters and the report
// of a copy.
func (e *Env) StateDir() string {
	return filepath.Join(e.Manifest.Paths.Envs(), cmp.Or(e.Name, DefaultName))
}

// Names returns the names of the stands of the project m that have a state
// directory on this machine: the driver makes it when it starts a stand,
// and it stays until the state of the stand is removed. The default stand
// comes first, as "", then the copies by name.
func Names(m *manifest.Manifest) ([]string, error) {
	entries, err := os.ReadDir(m.Paths.Envs())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		switch name := e.Name(); {
		case !e.IsDir(): // a file is no stand
		case name == DefaultName:
			names = slices.Insert(names, 0, "")
		case CheckName(name) == nil:
			names = append(names, name)
		}
	}
	return names, nil
}

// ReportDir returns the directory of the latest report of the stand: the
// manifest's report for the default stand, report/ in StateDir for a copy.
// Its CoverReport holds the coverage report.
func (e *Env) ReportDir() string {
	if e.Name == "" {
		return e.Manifest.Path(e.Manifest.Report)
	}
	return filepath.Join(e.StateDir(), "report")
}

// CoverReport is the directory of the coverage report in a report
// directory: stend writes it on this machine, and a copy of the report of
// hurl leaves it alone.
const CoverReport = "coverage"

// CoverReportDir returns the directory of the coverage report of the
// stand, in its ReportDir.
func (e *Env) CoverReportDir() string {
	return filepath.Join(e.ReportDir(), CoverReport)
}

// CoverDir returns the directory of the coverage counters, which the
// application writes through GOCOVERDIR.
func (e *Env) CoverDir() string {
	return filepath.Join(e.StateDir(), "covdata")
}

// startedFile is the file of the state directory that remembers how stend
// up started the stand.
const startedFile = "started.json"

// started is how stend up started a stand.
type started struct {
	Source     string `json:"source,omitempty"`
	FixedPorts bool   `json:"fixed_ports,omitempty"`
	Cover      bool   `json:"cover,omitempty"`
	// Manifest is the fingerprint of the manifest; "" of a stand that a
	// stend before v0.14 started.
	Manifest string `json:"manifest,omitempty"`
}

// SaveStarted writes Source, FixedPorts and Cover of e into its state
// directory: stend up starts the stand with them, which may come from its
// flags, and the commands after it read them back with LoadStarted. It also
// writes what ManifestChanged compares the manifest with.
func (e *Env) SaveStarted() error {
	sum, err := e.Manifest.StandFingerprint()
	if err != nil {
		return err
	}
	data, err := json.Marshal(started{Source: e.Source,
		FixedPorts: e.FixedPorts, Cover: e.Cover, Manifest: sum})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(e.StateDir(), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(e.StateDir(), startedFile),
		append(data, '\n'), 0o644)
}

// LoadStarted sets Source, FixedPorts and Cover of e as the last stend up
// of the stand saved them; ok is false when none did, and e is as it was.
func (e *Env) LoadStarted() (ok bool, err error) {
	st, ok, err := e.readStarted()
	if !ok || err != nil {
		return false, err
	}
	e.Source, e.FixedPorts, e.Cover = st.Source, st.FixedPorts, st.Cover
	return true, nil
}

// ManifestChanged tells whether the manifest describes another stand than the
// one the last stend up started. A stand without a record of it has not
// changed.
func (e *Env) ManifestChanged() (bool, error) {
	st, ok, err := e.readStarted()
	if !ok || err != nil || st.Manifest == "" {
		return false, err
	}
	sum, err := e.Manifest.StandFingerprint()
	return err == nil && sum != st.Manifest, err
}

// readStarted returns what SaveStarted wrote; ok is false when it did not.
func (e *Env) readStarted() (st started, ok bool, err error) {
	path := filepath.Join(e.StateDir(), startedFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return started{}, false, nil
	}
	if err != nil {
		return started{}, false, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return started{}, false, fmt.Errorf("%s: %w", path, err)
	}
	return st, true, nil
}

// CheckName checks the name of a stand (--name): "" is the default stand;
// a copy follows the rule of project names (manifest.CheckProjectName), so
// that it can be a part of the compose project name, and is not
// DefaultName, which the default stand's files take.
func CheckName(name string) error {
	if name == "" {
		return nil
	}
	if err := manifest.CheckProjectName(name); err != nil {
		return fmt.Errorf("--name %w", err)
	}
	if name == DefaultName {
		return fmt.Errorf("--name %q is the default stand: leave --name out",
			name)
	}
	return nil
}

// Stdio connects the streams of a command. A nil reader reads nothing; a nil
// writer drops the output, unless a method says otherwise.
type Stdio struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// TTY runs the command in a terminal: Stdin and Stdout are the terminal
	// stend runs in, as for an interactive shell.
	TTY bool
}

// Service is a service of a stand that has a container, as the driver
// found it.
type Service struct {
	// Name is the name of the service in the compose files.
	Name string
	// State is the state of its container as Docker names it: running,
	// exited, created, restarting, paused, dead.
	State string
	// Health is the state of its health check: starting, healthy or
	// unhealthy; empty without one.
	Health string
	// ExitCode is the exit code of an exited container.
	ExitCode int
	// Ports are its ports published on this machine.
	Ports []Port
	// Replaced names the directories of the project, such as tests, that
	// are others now than those its container was started with, and still
	// has.
	Replaced []string
}

// Addr returns the address on this machine, host:port, of the TCP port
// port of the service; ok is false when it is not published.
func (s Service) Addr(port int) (addr string, ok bool) {
	for _, p := range s.Ports {
		if p.Protocol == "tcp" && p.Target == port {
			return p.Addr, true
		}
	}
	return "", false
}

// Port is a port of a service published on this machine.
type Port struct {
	// Target is the port in the container.
	Target int
	// Protocol is tcp or udp.
	Protocol string
	// Addr is the address on this machine, host:port. A published port may
	// change when its container restarts.
	Addr string
}

// LogsOptions selects the part of a log.
type LogsOptions struct {
	// Follow keeps writing new lines until the context ends.
	Follow bool
	// Tail keeps only the last Tail lines; 0 keeps all of them.
	Tail int
}

// Driver starts, changes and removes environments. Every method takes the
// environment it works on, so one driver serves many of them.
type Driver interface {
	// Provision builds and starts env and waits until the application and
	// the sidecar are healthy. On a running env it applies what changed and
	// leaves the rest running.
	Provision(ctx context.Context, env *Env) error
	// Destroy stops and removes env; volumes also removes its volumes.
	Destroy(ctx context.Context, env *Env, volumes bool) error
	// Restart recreates a service with vars added to its environment; nil
	// vars recreate it with the environment of the compose files.
	Restart(ctx context.Context, env *Env, service string,
		vars map[string]string) error
	// Stop stops a service and keeps its container.
	Stop(ctx context.Context, env *Env, service string) error
	// Start starts a stopped service again.
	Start(ctx context.Context, env *Env, service string) error
	// RestartContainer stops and starts the container of a service and
	// waits until it is ready. The container and its environment stay, and
	// no other service is touched: a one-shot service it depends on, as one
	// that seeds the database, does not run again, as Start may run it.
	RestartContainer(ctx context.Context, env *Env, service string) error
	// Exec runs cmd in a running service and returns its exit code; the
	// error is for a command that could not run, ErrNotRunning for a
	// service that is not running.
	Exec(ctx context.Context, env *Env, service string, cmd []string,
		s Stdio) (int, error)
	// Logs writes the log of a service, of all services when service is "".
	Logs(ctx context.Context, env *Env, service string, w io.Writer,
		opts LogsOptions) error
	// Services returns the services of env that have a container, running
	// or not, sorted by name, with the ports they publish on this machine.
	// A stand that is not up has none. A published port may change when its
	// container restarts: look it up each time.
	Services(ctx context.Context, env *Env) ([]Service, error)
}

// SameDir tells whether the paths a and b name one directory, also through
// a symbolic link.
func SameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(fa, fb)
}
