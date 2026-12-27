// Package compose is the environment driver for docker compose. It runs the
// docker compose command, as users do, rather than a Go library: the stand
// is the one a user gets from the same files by hand.
package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/manifest"
)

// minVersion is the oldest compose stend works with: the generated override
// file needs !reset and !override, which came in 2.24.
const minVersion = "2.24"

// minMajor and minMinor are the numbers of minVersion.
var minMajor, minMinor, _ = parseVersion(minVersion)

// ErrNoDocker means that the docker command is not installed.
var ErrNoDocker = errors.New("docker not found: stend needs Docker " +
	"with compose " + minVersion + " or later")

// Cmd is one run of a program.
type Cmd struct {
	Name   string
	Args   []string
	Env    []string // the whole environment
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// Runner runs a command to its end and returns its exit code. The error is
// for a command that could not run or was stopped by ctx. Tests replace it
// by a runner that records the commands.
type Runner func(ctx context.Context, c Cmd) (int, error)

// waitDelay bounds the wait for the output of a program stopped by its
// context: docker runs compose as a process of its own, which outlives a
// docker killed by the context and keeps the output open.
const waitDelay = time.Second

// Exec is the Runner that starts the program on this machine.
func Exec(ctx context.Context, c Cmd) (int, error) {
	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	cmd.Env, cmd.WaitDelay = c.Env, waitDelay
	cmd.Stdin, cmd.Stdout, cmd.Stderr = c.Stdin, c.Stdout, c.Stderr
	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	if ctx.Err() != nil {
		return -1, ctx.Err()
	}
	if e, ok := errors.AsType[*exec.ExitError](err); ok && e.Exited() {
		return e.ExitCode(), nil
	}
	return -1, err
}

// Error is a docker command that exited with a code other than 0.
type Error struct {
	Cmd  string // as shown: "docker compose config"
	Code int
	// Stderr is what the command wrote to stderr, when it was not shown.
	Stderr string
}

func (e *Error) Error() string {
	if e.Stderr == "" {
		return fmt.Sprintf("%s: exit status %d", e.Cmd, e.Code)
	}
	return fmt.Sprintf("%s: %s", e.Cmd, e.Stderr)
}

// Command runs docker compose for one stand: every call gets the same
// project name, project directory, files and env files.
type Command struct {
	// Project is the compose project name, the ID of the stand.
	Project string
	// Dir is the project directory: relative paths in the compose files
	// start there, also in a file under .stend/. Empty, with no Files, it
	// is left out: compose then finds the containers, networks and volumes
	// of the project by its label (see byName).
	Dir string
	// Files are the compose files, absolute; later ones change earlier ones.
	Files []string
	// EnvFiles are the env files for ${VAR} in the compose files, absolute;
	// a later one wins. Without them compose does not read .env either, so
	// the compose files see the variables the manifest sees.
	EnvFiles []string
	// allProfiles turns on every profile of the compose files. Without it
	// compose sees those of COMPOSE_PROFILES, which may be others than when
	// the stand started, and down leaves the services of the rest.
	allProfiles bool
	// Vars are extra variables for the compose files: environ.SourceVar
	// and compose.env. They win over the environment and the env files.
	Vars map[string]string
	// Environ is the environment of the command; nil is the environment of
	// this process.
	Environ []string
	// Runner runs the command; nil is Exec.
	Runner Runner
}

// New returns the docker compose command of the stand env. Without
// compose.files in the manifest the files are those compose itself would
// take in the project directory. run nil is Exec.
func New(env *environ.Env, run Runner) (*Command, error) {
	if err := environ.CheckName(env.Name); err != nil {
		return nil, err
	}
	m := env.Manifest
	files, err := composeFiles(m)
	if err != nil {
		return nil, err
	}
	envFiles := make([]string, len(m.EnvFiles))
	for i, f := range m.EnvFiles {
		envFiles[i] = m.Path(f)
	}
	vars := map[string]string{}
	if env.Source != "" {
		vars[environ.SourceVar] = env.Source
	}
	maps.Copy(vars, m.Compose.Env)
	return &Command{
		Project:  env.ID(),
		Dir:      m.Paths.Root,
		Files:    files,
		EnvFiles: envFiles,
		Vars:     vars,
		Environ:  env.Environ,
		Runner:   run,
	}, nil
}

// The files compose looks for in the project directory when it is given
// none, in its order: the first file found, and the first override file.
var (
	defaultFiles = []string{
		"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml",
	}
	overrideFiles = []string{
		"compose.override.yml", "compose.override.yaml",
		"docker-compose.override.yml", "docker-compose.override.yaml",
	}
)

// composeFiles returns the compose files of m as absolute paths.
func composeFiles(m *manifest.Manifest) ([]string, error) {
	if len(m.Compose.Files) > 0 {
		files := make([]string, len(m.Compose.Files))
		for i, f := range m.Compose.Files {
			files[i] = m.Path(f)
		}
		return files, nil
	}
	files := DefaultFiles(m.Paths.Root)
	if len(files) == 0 {
		return nil, fmt.Errorf("%s: %w, and %s has none of %s",
			m.Paths.Rel(m.Paths.Manifest()), errNoFiles, m.Paths.Root,
			strings.Join(defaultFiles, ", "))
	}
	return files, nil
}

// requiredSource matches ${STEND_SOURCE:?message} and ${STEND_SOURCE?message}
// of a compose file: compose refuses the file while the variable is not set.
// $${ is a literal ${.
var requiredSource = regexp.MustCompile(
	`(?:^|[^$])\$\{` + environ.SourceVar + `:?\?`)

// RequiresSource tells whether a compose file of m does not work without
// environ.SourceVar, which compose.env does not set either. Comments do not
// count. A file that cannot be read requires nothing: compose reports it.
func RequiresSource(m *manifest.Manifest) bool {
	if m.Compose.Env[environ.SourceVar] != "" {
		return false
	}
	files, err := composeFiles(m)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(files, func(file string) bool {
		data, err := os.ReadFile(file)
		if err != nil {
			return false
		}
		for line := range strings.Lines(string(data)) {
			comment := strings.HasPrefix(strings.TrimSpace(line), "#")
			if !comment && requiredSource.MatchString(line) {
				return true
			}
		}
		return false
	})
}

// lacksSource tells whether compose refuses the files of the stand env
// because nothing gives them environ.SourceVar: no source is known, and
// neither the environment nor the env files of the manifest set the
// variable. compose.env wins over them all.
func lacksSource(env *environ.Env) bool {
	if _, ok := env.Manifest.Compose.Env[environ.SourceVar]; !ok {
		if env.Source != "" {
			return false
		}
		if env.Vars != nil {
			if v, _ := env.Vars.Lookup(environ.SourceVar); v != "" {
				return false
			}
		}
	}
	return RequiresSource(env.Manifest)
}

// byName returns the compose command of the project id by its name alone,
// without its files: with the name and without --file compose reads no
// compose file, not even one of the working directory, and Env drops
// COMPOSE_FILE. compose finds the containers, networks and volumes of the
// project by its label.
func byName(id string, environ []string, run Runner) *Command {
	return &Command{Project: id, Environ: environ, Runner: run}
}

// errNoFiles means that the manifest names no compose files, and the
// project directory has none of those compose takes by default.
var errNoFiles = errors.New("compose.files: not set")

// DefaultFiles returns the compose files compose itself takes in dir when
// it is given none, as absolute paths: the first of its usual names, then
// the first override file. It is nil when dir has none of the usual names.
func DefaultFiles(dir string) []string {
	base, ok := firstFile(dir, defaultFiles)
	if !ok {
		return nil
	}
	files := []string{base}
	if o, ok := firstFile(dir, overrideFiles); ok {
		files = append(files, o)
	}
	return files
}

// firstFile returns the first of names that is a file in dir.
func firstFile(dir string, names []string) (string, bool) {
	for _, name := range names {
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, true
		}
	}
	return "", false
}

// args returns the arguments of docker for the compose command args:
// "compose", the project, the files, the env files and the profiles, then
// args.
func (c *Command) args(args ...string) []string {
	a := []string{"compose", "--project-name", c.Project}
	if c.Dir != "" {
		a = append(a, "--project-directory", c.Dir)
	}
	for _, f := range c.Files {
		a = append(a, "--file", f)
	}
	for _, f := range c.EnvFiles {
		a = append(a, "--env-file", f)
	}
	if c.allProfiles {
		a = append(a, "--profile", "*")
	}
	return append(a, args...)
}

// controlled are variables of compose that stend sets itself or leaves
// unset: taken from the environment, they would change the files, the env
// files or the project of the stand.
var controlled = []string{
	"COMPOSE_DISABLE_ENV_FILE", "COMPOSE_ENV_FILES", "COMPOSE_FILE",
	"COMPOSE_PROJECT_NAME",
}

// env returns the environment of the command: Environ without the variables
// stend controls, then Vars, COMPOSE_PROJECT_NAME and, without env files,
// COMPOSE_DISABLE_ENV_FILE.
func (c *Command) env() []string {
	set := map[string]string{}
	maps.Copy(set, c.Vars)
	set["COMPOSE_PROJECT_NAME"] = c.Project
	if len(c.EnvFiles) == 0 {
		set["COMPOSE_DISABLE_ENV_FILE"] = "1"
	}
	base := c.Environ
	if base == nil {
		base = os.Environ()
	}
	var env []string
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if _, ok := set[k]; ok || slices.Contains(controlled, k) {
			continue
		}
		env = append(env, kv)
	}
	for _, k := range slices.Sorted(maps.Keys(set)) {
		env = append(env, k+"="+set[k])
	}
	return env
}

// Run runs the compose command args with its streams connected to s. An
// exit code other than 0 is an *Error; when s.Stderr is nil, the error
// carries what compose wrote to stderr.
func (c *Command) Run(ctx context.Context, s environ.Stdio, args ...string) error {
	name := "docker compose"
	if len(args) > 0 {
		name += " " + args[0]
	}
	return c.run(ctx, name, c.args(args...), s)
}

// Output runs the compose command args and returns its stdout. Its stderr
// goes into the error, or nowhere when the command succeeds.
func (c *Command) Output(ctx context.Context, args ...string) ([]byte, error) {
	var out bytes.Buffer
	err := c.Run(ctx, environ.Stdio{Stdout: &out}, args...)
	return out.Bytes(), err
}

// docker runs docker with args, not a compose command of the stand, and
// returns its stdout; name is the command as errors show it.
func (c *Command) docker(ctx context.Context, name string, args ...string) (string, error) {
	var out bytes.Buffer
	err := c.run(ctx, name, args, environ.Stdio{Stdout: &out})
	return out.String(), err
}

// dockerPS returns the lines docker ps writes in format, one for every
// container, running or not, that has label, name=value. Empty lines are
// left out.
func (c *Command) dockerPS(ctx context.Context, label, format string) ([]string, error) {
	out, err := c.docker(ctx, "docker ps", "ps", "--all",
		"--filter", "label="+label, "--format", format)
	if err != nil {
		return nil, err
	}
	var lines []string
	for line := range strings.Lines(out) {
		if line = strings.TrimRight(line, "\r\n"); line != "" {
			lines = append(lines, line)
		}
	}
	return lines, nil
}

// labelField returns the value of label in a format of docker ps.
func labelField(label string) string {
	return `{{.Label "` + label + `"}}`
}

// run runs docker with args; name is the command as errors show it.
func (c *Command) run(ctx context.Context, name string, args []string, s environ.Stdio) error {
	cmd := Cmd{
		Name: "docker", Args: args, Env: c.env(),
		Stdin: s.Stdin, Stdout: s.Stdout, Stderr: s.Stderr,
	}
	var stderr bytes.Buffer
	if cmd.Stderr == nil {
		cmd.Stderr = &stderr
	}
	run := c.Runner
	if run == nil {
		run = Exec
	}
	code, err := run(ctx, cmd)
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return fmt.Errorf("%s: %w", name, ErrNoDocker)
	case err != nil:
		return fmt.Errorf("%s: %w", name, err)
	case code != 0:
		msg := strings.TrimSpace(stderr.String())
		return &Error{Cmd: name, Code: code, Stderr: msg}
	}
	return nil
}

// CheckVersion checks that docker and its compose plugin are installed and
// that compose is minVersion or later, and returns the version of compose.
// Each problem is one line that says what stend needs; it is ErrNoDocker
// when the docker command is not installed.
func (c *Command) CheckVersion(ctx context.Context) (string, error) {
	out, err := c.docker(ctx, "docker compose version", "compose", "version",
		"--short")
	if errors.Is(err, ErrNoDocker) {
		return "", ErrNoDocker
	}
	if e, ok := errors.AsType[*Error](err); ok {
		return "", fmt.Errorf("docker compose is not available (%s): stend needs compose %s or later",
			firstLine(e.Stderr, e.Error()), minVersion)
	}
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(out)
	major, minor, ok := parseVersion(v)
	switch {
	case !ok:
		return "", fmt.Errorf("docker compose version %q: want a version "+
			"like 2.24.0", v)
	case major < minMajor || major == minMajor && minor < minMinor:
		return "", fmt.Errorf("docker compose %s is too old: stend needs "+
			"compose %s or later", v, minVersion)
	}
	return v, nil
}

// ServerArch returns the architecture of the Docker server as Go names it
// (amd64, arm64): the stand runs there, and with it the binaries a build on
// this machine writes for it. It needs a running Docker daemon.
func (c *Command) ServerArch(ctx context.Context) (string, error) {
	return c.server(ctx, "Arch", "architecture")
}

// ServerVersion returns the version of the Docker server. It needs a
// running Docker daemon: without one the error tells why docker could not
// reach it.
func (c *Command) ServerVersion(ctx context.Context) (string, error) {
	return c.server(ctx, "Version", "version")
}

// server returns field of the server part of `docker version`; what names
// it in errors.
func (c *Command) server(ctx context.Context, field, what string) (string, error) {
	out, err := c.docker(ctx, "docker version", "version", "--format",
		"{{.Server."+field+"}}")
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(out)
	if v == "" {
		return "", fmt.Errorf("docker version: the Docker server did not "+
			"name its %s", what)
	}
	return v, nil
}

// parseVersion reads the major and minor numbers of a version: 2.24.6,
// v2.24.0, 2.24.6-desktop.1.
func parseVersion(v string) (major, minor int, ok bool) {
	v = strings.TrimPrefix(v, "v")
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 2 {
		return 0, 0, false
	}
	minorPart, _, _ := strings.Cut(parts[1], "-")
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(minorPart)
	return major, minor, err1 == nil && err2 == nil
}

// firstLine returns the first line of s that is not empty, else def.
func firstLine(s, def string) string {
	for line := range strings.Lines(s) {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return def
}

// Config is what the generated files need from the result of
// `docker compose config --format json`: the compose files merged, with
// their variables expanded and their paths absolute.
type Config struct {
	Services map[string]Service  `json:"services"`
	Networks map[string]Resource `json:"networks"`
	Volumes  map[string]Resource `json:"volumes"`
}

// Service is a service of the compose files.
type Service struct {
	Image         string                 `json:"image"`
	Build         *Build                 `json:"build"`
	ContainerName string                 `json:"container_name"`
	Ports         []Port                 `json:"ports"`
	Expose        []string               `json:"expose"`
	NetworkMode   string                 `json:"network_mode"`
	Networks      map[string]*Attachment `json:"networks"`
	DependsOn     map[string]Dependency  `json:"depends_on"`
	Volumes       []Mount                `json:"volumes"`
	Environment   map[string]string      `json:"environment"`
	Healthcheck   *Healthcheck           `json:"healthcheck"`
}

// Build is how compose builds the image of a service: stend needs only to
// know that it does.
type Build struct{}

// Port is a port of a service that the compose files publish; stend
// publishes it again on a port Docker chooses (see ephemeral).
type Port struct {
	Target   int    `json:"target"`
	Protocol string `json:"protocol"`
}

// Attachment is how a service joins a network. It is nil when the files
// say nothing about it but the network.
type Attachment struct {
	Aliases []string `json:"aliases"`
}

// Dependency is an entry of depends_on.
type Dependency struct {
	Condition string `json:"condition"`
	Required  bool   `json:"required"`
}

// Mount is an entry of the volumes of a service.
type Mount struct {
	Type     string `json:"type"`
	Source   string `json:"source"`
	ReadOnly bool   `json:"read_only"`
}

// Healthcheck is the health check of a service.
type Healthcheck struct {
	Disable bool `json:"disable"`
}

// Resource is a network or a named volume of the compose files. Name is the
// name it gets in Docker; compose sets it to <project>_<key> unless the
// files fix it.
type Resource struct {
	Name     string `json:"name"`
	External bool   `json:"external"`
}

// Config runs `docker compose config --format json` and returns the part of
// its result the generated files need.
func (c *Command) Config(ctx context.Context) (*Config, error) {
	out, err := c.Output(ctx, "config", "--format", "json")
	if err != nil {
		return nil, err
	}
	return parseConfig(out)
}

func parseConfig(data []byte) (*Config, error) {
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("docker compose config: %w", err)
	}
	return &cfg, nil
}
