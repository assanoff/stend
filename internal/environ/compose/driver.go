package compose

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/assanoff/stend/internal/environ"
)

// OverrideFile is the override file of the stand (see Override), in its
// state directory.
const OverrideFile = "override.yml"

// DefaultHealthTimeout is how long the driver waits for a service to get
// ready, unless Driver.HealthTimeout says otherwise.
const DefaultHealthTimeout = 2 * time.Minute

const (
	// defaultPoll is how often the driver looks at a service it waits for.
	defaultPoll = 500 * time.Millisecond
	// probeTimeout bounds one request of a health check.
	probeTimeout = 3 * time.Second
	// logTail is how many lines of its log the error of a service that did
	// not get ready shows.
	logTail = 20
	// sidecarHealth is the health check of the sidecar's API.
	sidecarHealth = "/api/health"
)

// Labels compose puts on the containers of a project.
const (
	projectLabel    = "com.docker.compose.project"
	serviceLabel    = "com.docker.compose.service"
	workingDirLabel = "com.docker.compose.project.working_dir"
)

// The environment files of Restart in the state directory are
// env-<service>.yml.
const (
	envFilePrefix = "env-"
	envFileSuffix = ".yml"
)

// serviceName is the rule of compose for service names, without a leading
// hyphen: docker would read such a name as an option.
var serviceName = regexp.MustCompile(`^[a-zA-Z0-9._][a-zA-Z0-9._-]*$`)

var _ environ.Driver = (*Driver)(nil)

// Driver is the environ.Driver of docker compose. Each stand is a compose
// project of its own (env.ID()); the files stend writes for it are in its
// state directory. The zero value runs docker on this machine.
type Driver struct {
	// Runner runs docker; nil is Exec.
	Runner Runner
	// Version is the version of this binary: a generated sidecar runs its
	// image unless the manifest names one.
	Version string
	// Progress receives the output of the commands that build, start, stop
	// and remove services; nil drops it, and their errors carry compose's
	// stderr.
	Progress io.Writer
	// HealthTimeout bounds the wait for a service to get ready; 0 is
	// DefaultHealthTimeout.
	HealthTimeout time.Duration
	// Client runs the health checks over HTTP; nil is http.DefaultClient.
	Client *http.Client

	poll    time.Duration // 0 is defaultPoll
	targets sync.Map      // targetKey to *target, for Exec
}

// ForeignError is a stand whose compose project was started in another
// project directory, as by another checkout of the same test repository,
// or holds containers that stend did not start. The driver leaves such a
// stand alone: down here would remove the stand of the other checkout, or
// containers and volumes that are not stend's.
type ForeignError struct {
	ID  string // of the stand
	Dir string // the project directory it was started in
	// Gone means that Dir no longer exists.
	Gone bool
	// Unmanaged means that a container of the compose project lacks
	// environ.ManagedLabel: it was started by hand or by another tool.
	Unmanaged bool
}

func (e *ForeignError) Error() string {
	if e.Unmanaged {
		return fmt.Sprintf("the compose project %s has containers that "+
			"stend did not start (no label %s): stend leaves them alone; "+
			"remove them, or start a copy here with --name", e.ID,
			environ.ManagedLabel)
	}
	if e.Gone {
		return fmt.Sprintf("the stand %s was started in %s, which is gone: "+
			"remove it with stend prune, or start a copy here with --name",
			e.ID, e.Dir)
	}
	return fmt.Sprintf("the stand %s belongs to %s: run stend there, or "+
		"start a copy here with --name", e.ID, e.Dir)
}

// Is makes a ForeignError match environ.ErrForeign.
func (e *ForeignError) Is(target error) bool {
	return target == environ.ErrForeign
}

// Provision builds and starts the stand env and waits until the application
// and the sidecar are ready. It checks compose, refuses a stand of another
// directory, resolves the compose files with `config`, writes the override
// file and, when the files do not describe the sidecar, the sidecar's files
// into the state directory, and runs `build` and `up -d` with them. On a
// running stand compose recreates only what changed. A stand that needs
// others, or that another needs, joins their network before its containers
// start (see link). The environment of Restart is dropped: up gives the stand
// of the files. With env.Cover the counters of an earlier binary go (see
// freshCounters).
func (d *Driver) Provision(ctx context.Context, env *environ.Env) error {
	c, err := New(env, d.Runner)
	if err != nil {
		return err
	}
	if _, err := c.CheckVersion(ctx); err != nil {
		return err
	}
	if err := checkOwner(ctx, c, env); err != nil {
		return err
	}
	if err := makeDirs(env); err != nil {
		return err
	}
	// The project's files only: with the generated ones Override would
	// take the generated sidecar for a described one.
	cfg, err := c.Config(ctx)
	if err != nil {
		return err
	}
	override, err := Override(env, cfg)
	if err != nil {
		return err
	}
	path := filepath.Join(env.StateDir(), OverrideFile)
	if err := os.WriteFile(path, override, 0o644); err != nil {
		return err
	}
	if env.Name != "" && d.Progress != nil {
		for _, m := range sharedMounts(env, cfg) {
			fmt.Fprintf(d.Progress, "[WARN] %s: every stand of the project "+
				"writes there, as this copy does\n", m)
		}
	}
	if err := WriteSidecar(env, cfg, d.Version); err != nil {
		return err
	}
	if err := removeEnvFiles(env); err != nil {
		return err
	}
	if c, err = d.command(env); err != nil {
		return err
	}
	if err := c.Run(ctx, d.progress(), "build"); err != nil {
		return err
	}
	if err := d.link(ctx, c, env); err != nil {
		return err
	}
	if err := c.Run(ctx, d.progress(), "up", "-d"); err != nil {
		return err
	}
	m := env.Manifest
	if err := d.wait(ctx, c, env, m.App.Service, m.Stend.Service); err != nil {
		return err
	}
	if !env.Cover {
		return nil
	}
	return d.freshCounters(ctx, c, env)
}

// freshCounters starts the application of the stand env again on an empty
// directory of coverage counters when it holds those of another binary, as
// the one before the last build: they would go into the next coverage
// report, with blocks of sources that changed since. A binary writes its
// meta-data file, covmeta.<hash>, when it starts, and its counters when it
// stops; the counters of the binary that runs stay.
func (d *Driver) freshCounters(ctx context.Context, c *Command,
	env *environ.Env) error {
	meta, err := filepath.Glob(filepath.Join(env.CoverDir(), "covmeta.*"))
	if err != nil || len(meta) < 2 {
		return err
	}
	app := env.Manifest.App.Service
	if err := c.Run(ctx, d.progress(), "stop", app); err != nil {
		return err
	}
	if err := clearDir(env.CoverDir()); err != nil {
		return err
	}
	if err := c.Run(ctx, d.progress(), "start", app); err != nil {
		return err
	}
	return d.wait(ctx, c, env, app)
}

// clearDir removes the entries of the directory dir and keeps dir: a
// container mounts it.
func clearDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// sharedMounts returns the directories of this machine that services of
// the stand env other than the application mount writable, as "<service>
// mounts <dir>": the override file leaves them as they are, so the copies of
// a stand share them, as two databases on one data directory would.
func sharedMounts(env *environ.Env, cfg *Config) []string {
	var shared []string
	for _, name := range slices.Sorted(maps.Keys(cfg.Services)) {
		if name == env.Manifest.App.Service {
			continue
		}
		for _, v := range cfg.Services[name].Volumes {
			if v.Type != "bind" || v.ReadOnly {
				continue
			}
			if fi, err := os.Stat(v.Source); err == nil && fi.IsDir() {
				shared = append(shared, name+" mounts "+v.Source)
			}
		}
	}
	return shared
}

// makeDirs creates the directories the stand mounts: compose does not
// create the source of a bind mount of the long syntax.
func makeDirs(env *environ.Env) error {
	dirs := []string{env.StateDir(), env.ReportDir()}
	if env.Cover {
		dirs = append(dirs, env.CoverReportDir())
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if !env.Cover {
		return nil
	}
	// The application may run as a user who is not the owner of the
	// directory, and has to write its counters there.
	if err := os.MkdirAll(env.CoverDir(), 0o777); err != nil {
		return err
	}
	return os.Chmod(env.CoverDir(), 0o777)
}

// Destroy stops and removes the stand env, its volumes too with volumes.
// It refuses a stand of another directory. The files of the state
// directory stay. When compose fails with the files of the stand, as after
// a service of the stand was renamed in them or a variable they need was
// unset, or the project directory has lost the compose files compose takes
// by default, Destroy removes the stand by its project name alone, as
// prune does: compose finds its containers, networks and volumes by their
// label. So it does, without trying the files, when they need sources that
// are not known (see address). A network of needed stands goes with the last
// stand on it.
func (d *Driver) Destroy(ctx context.Context, env *environ.Env,
	volumes bool) error {
	if err := d.destroy(ctx, env, volumes); err != nil {
		return err
	}
	docker := &Command{Environ: env.Environ, Runner: d.Runner}
	for _, l := range links(env) {
		if err := docker.removeUnused(ctx, l.network); err != nil {
			return err
		}
	}
	return nil
}

// destroy is Destroy without the networks of needed stands.
func (d *Driver) destroy(ctx context.Context, env *environ.Env,
	volumes bool) error {
	c, err := d.address(env)
	noFiles := errors.Is(err, errNoFiles)
	if noFiles {
		c = byName(env.ID(), env.Environ, d.Runner)
	} else if err != nil {
		return err
	}
	if err := checkOwner(ctx, c, env); err != nil {
		return err
	}
	args := []string{"down", "--remove-orphans"}
	if volumes {
		args = append(args, "--volumes")
	}
	if noFiles {
		return d.downByName(ctx, c, args, fmt.Sprintf("%v; removing the "+
			"stand %s", err, c.Project))
	}
	err = c.Run(ctx, d.progress(), args...)
	var e *Error
	if !errors.As(err, &e) || len(c.Files) == 0 {
		return err
	}
	why := "compose failed with the files of the stand " + c.Project +
		"; removing it"
	if err2 := d.downByName(ctx, c, args, why); err2 != nil {
		return errors.Join(err, err2)
	}
	return nil
}

// downByName runs docker compose args for the stand of c by its project
// name alone, without its files; why, on the progress stream, says why.
func (d *Driver) downByName(ctx context.Context, c *Command, args []string,
	why string) error {
	if d.Progress != nil {
		fmt.Fprintf(d.Progress, "[WARN] %s by its project name\n", why)
	}
	bare := byName(c.Project, c.Environ, c.Runner)
	return bare.Run(ctx, d.progress(), args...)
}

// Restart recreates service with vars added to its environment, by an
// environment file next to the override file, and waits until it is ready.
// Nil or empty vars remove the file: the service gets the environment of
// the compose files again. The services it depends on are left as they are.
func (d *Driver) Restart(ctx context.Context, env *environ.Env,
	service string, vars map[string]string) error {
	if err := checkService(service); err != nil {
		return err
	}
	c, err := New(env, d.Runner)
	if err != nil {
		return err
	}
	if err := checkOwner(ctx, c, env); err != nil {
		return err
	}
	if err := writeEnvFile(env, service, vars); err != nil {
		return err
	}
	if c, err = d.command(env); err != nil {
		return err
	}
	args := []string{"--no-deps", "--force-recreate", service}
	if len(links(env)) > 0 {
		if err := d.link(ctx, c, env, args...); err != nil {
			return err
		}
		args = []string{"--no-deps", service} // link has recreated it
	}
	err = c.Run(ctx, d.progress(), append([]string{"up", "-d"}, args...)...)
	if err != nil {
		return err
	}
	return d.wait(ctx, c, env, service)
}

// writeEnvFile writes the environment file of Restart for service, or
// removes it when vars is empty. Its values may be secrets: only the owner
// may read it.
func writeEnvFile(env *environ.Env, service string,
	vars map[string]string) error {
	path := filepath.Join(env.StateDir(), envFilePrefix+service+envFileSuffix)
	if len(vars) == 0 {
		err := os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	environment := mapping()
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		add(environment, k, literal(vars[k]))
	}
	s := mapping()
	add(s, "environment", environment)
	services := mapping()
	add(services, service, s)
	doc := mapping()
	add(doc, "services", services)
	doc.HeadComment = "Written by stend for the stand " + env.ID() +
		" when it restarted " + service + " with this environment; up " +
		"removes it."
	data, err := encode(doc, env.ID(), "environment file")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(env.StateDir(), 0o755); err != nil {
		return err
	}
	return writePrivate(path, data)
}

// removeEnvFiles removes the environment files of Restart.
func removeEnvFiles(env *environ.Env) error {
	entries, err := os.ReadDir(env.StateDir())
	if err != nil {
		return err
	}
	for _, e := range entries {
		if isEnvFile(e.Name()) {
			if err := os.Remove(filepath.Join(env.StateDir(),
				e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func isEnvFile(name string) bool {
	return strings.HasPrefix(name, envFilePrefix) &&
		strings.HasSuffix(name, envFileSuffix)
}

// Stop stops service and keeps its container.
func (d *Driver) Stop(ctx context.Context, env *environ.Env,
	service string) error {
	if err := checkService(service); err != nil {
		return err
	}
	c, err := d.address(env)
	if err != nil {
		return err
	}
	return c.Run(ctx, d.progress(), "stop", service)
}

// Start starts a stopped service again and waits until it is ready.
func (d *Driver) Start(ctx context.Context, env *environ.Env,
	service string) error {
	if err := checkService(service); err != nil {
		return err
	}
	c, err := d.address(env)
	if err != nil {
		return err
	}
	if err := c.Run(ctx, d.progress(), "start", service); err != nil {
		return err
	}
	return d.wait(ctx, c, env, service)
}

// RestartContainer stops and starts the container of service, by compose
// restart, and waits until it is ready. Compose start would also run the
// one-shot services again that service depends on; --no-deps leaves the
// services that restart with it alone.
func (d *Driver) RestartContainer(ctx context.Context, env *environ.Env,
	service string) error {
	if err := checkService(service); err != nil {
		return err
	}
	c, err := d.address(env)
	if err != nil {
		return err
	}
	err = c.Run(ctx, d.progress(), "restart", "--no-deps", service)
	if err != nil {
		return err
	}
	return d.wait(ctx, c, env, service)
}

// Logs writes the log of service to w, of all services when service is "".
// With opts.Follow the end of ctx ends the log without an error.
func (d *Driver) Logs(ctx context.Context, env *environ.Env, service string,
	w io.Writer, opts environ.LogsOptions) error {
	if service != "" {
		if err := checkService(service); err != nil {
			return err
		}
	}
	c, err := d.address(env)
	if err != nil {
		return err
	}
	args := []string{"logs"}
	if opts.Follow {
		args = append(args, "--follow")
	}
	if opts.Tail > 0 {
		args = append(args, "--tail", strconv.Itoa(opts.Tail))
	}
	if service != "" {
		args = append(args, service)
	}
	err = c.Run(ctx, environ.Stdio{Stdout: w}, args...)
	if err != nil && opts.Follow && ctx.Err() != nil {
		return nil
	}
	return err
}

// Services returns the services of the stand env that have a container,
// running or not, with the ports they publish on this machine, sorted by
// name; by `docker compose ps`. It refuses a stand of another directory.
func (d *Driver) Services(ctx context.Context,
	env *environ.Env) ([]environ.Service, error) {
	c, err := d.address(env)
	if err != nil {
		return nil, err
	}
	if err := checkOwner(ctx, c, env); err != nil {
		return nil, err
	}
	containers, err := c.ps(ctx)
	if err != nil {
		return nil, err
	}
	services := make([]environ.Service, 0, len(containers))
	for _, ct := range containers {
		services = append(services, ct.service())
	}
	slices.SortStableFunc(services, func(a, b environ.Service) int {
		return strings.Compare(a.Name, b.Name)
	})
	return services, nil
}

// service returns the service of the container ct, with the ports it
// publishes on this machine.
func (ct container) service() environ.Service {
	return environ.Service{
		Name:     ct.Service,
		State:    ct.State,
		Health:   ct.Health,
		ExitCode: ct.ExitCode,
		Ports:    published(ct.Publishers),
	}
}

// published returns the ports of pubs that are published on this machine,
// one for each target, protocol and port: Docker gives a port published on
// every address twice, for IPv4 and IPv6, and the IPv4 one is kept.
func published(pubs []publisher) []environ.Port {
	pubs = slices.Clone(pubs)
	slices.SortStableFunc(pubs, func(a, b publisher) int {
		return cmp.Compare(strings.Count(a.URL, ":"), strings.Count(b.URL, ":"))
	})
	type key struct {
		target, port int
		protocol     string
	}
	seen := map[key]bool{}
	var ports []environ.Port
	for _, p := range pubs {
		k := key{p.TargetPort, p.PublishedPort, p.Protocol}
		if p.PublishedPort == 0 || seen[k] {
			continue
		}
		seen[k] = true
		ports = append(ports, environ.Port{
			Target:   p.TargetPort,
			Protocol: p.Protocol,
			Addr: net.JoinHostPort(localHost(p.URL),
				strconv.Itoa(p.PublishedPort)),
		})
	}
	slices.SortStableFunc(ports, func(a, b environ.Port) int {
		return cmp.Or(cmp.Compare(a.Target, b.Target),
			strings.Compare(a.Protocol, b.Protocol))
	})
	return ports
}

// localHost returns the host to reach a port published on host from this
// machine: 127.0.0.1 or ::1 for a port published on every address.
func localHost(host string) string {
	switch host {
	case "", "0.0.0.0":
		return "127.0.0.1"
	case "::":
		return "::1"
	}
	return host
}

// command returns the docker compose command of the stand env with the
// files stend wrote for it: the compose files of the project, then the
// override file, the sidecar file and the environment files of Restart that
// are in the state directory.
func (d *Driver) command(env *environ.Env) (*Command, error) {
	c, err := New(env, d.Runner)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(env.StateDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	has := map[string]bool{}
	var envFiles []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		has[e.Name()] = true
		if isEnvFile(e.Name()) {
			envFiles = append(envFiles, e.Name())
		}
	}
	var names []string
	for _, name := range []string{OverrideFile, SidecarFile} {
		if has[name] {
			names = append(names, name)
		}
	}
	for _, name := range append(names, envFiles...) {
		c.Files = append(c.Files, filepath.Join(env.StateDir(), name))
	}
	return c, nil
}

// address returns the docker compose command that addresses the containers
// of the stand env, to look at, stop, start or remove them: command, or
// byName when compose would refuse the files of the stand because its
// sources are not known on this machine. A command that builds or creates
// containers needs the files, and so the sources.
func (d *Driver) address(env *environ.Env) (*Command, error) {
	if err := environ.CheckName(env.Name); err != nil {
		return nil, err
	}
	if lacksSource(env) {
		return byName(env.ID(), env.Environ, d.Runner), nil
	}
	return d.command(env)
}

// progress returns the streams of the commands that change the stand.
func (d *Driver) progress() environ.Stdio {
	return progressStdio(d.Progress)
}

// progressStdio returns the streams of the commands whose output goes to
// progress; nil drops it.
func progressStdio(progress io.Writer) environ.Stdio {
	if progress == nil {
		return environ.Stdio{}
	}
	return environ.Stdio{Stdout: progress, Stderr: progress}
}

// IsServiceName tells whether name is a name of a service of compose that
// docker does not take for an option.
func IsServiceName(name string) bool {
	return serviceName.MatchString(name)
}

func checkService(service string) error {
	if !IsServiceName(service) {
		return fmt.Errorf("service %q: want the name of a service of the "+
			"stand", service)
	}
	return nil
}

// checkOwner returns a *ForeignError when containers of the compose project
// of env lack environ.ManagedLabel, or were started in another project
// directory.
func checkOwner(ctx context.Context, c *Command, env *environ.Env) error {
	owners, err := c.owners(ctx, c.Project)
	if err != nil {
		return err
	}
	root := env.Manifest.Paths.Root
	var foreign error
	for _, o := range owners {
		switch {
		case !o.managed:
			return &ForeignError{ID: c.Project, Dir: o.dir, Unmanaged: true}
		case foreign != nil, o.dir == "", environ.SameDir(o.dir, root):
			continue
		}
		foreign = &ForeignError{ID: c.Project, Dir: o.dir, Gone: gone(o.dir)}
	}
	return foreign
}

// owner is a container of a compose project as its labels tell who
// started it: stend, when it carries environ.ManagedLabel, in the project
// directory dir.
type owner struct {
	managed bool
	dir     string
}

// owners returns the containers of the compose project, running or not, by
// docker ps.
func (c *Command) owners(ctx context.Context, project string) ([]owner,
	error) {
	var out bytes.Buffer
	err := c.run(ctx, "docker ps", []string{"ps", "--all",
		"--filter", "label=" + projectLabel + "=" + project,
		"--format", `{{.Label "` + environ.ManagedLabel + `"}}` + "\t" +
			`{{.Label "` + workingDirLabel + `"}}`,
	}, environ.Stdio{Stdout: &out})
	if err != nil {
		return nil, err
	}
	var owners []owner
	for line := range strings.Lines(out.String()) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}
		managed, dir, _ := strings.Cut(line, "\t")
		owners = append(owners, owner{managed: managed == "true", dir: dir})
	}
	return owners, nil
}

// gone tells whether the directory dir no longer exists; an empty dir, or
// one that cannot be looked at, is not gone.
func gone(dir string) bool {
	if dir == "" {
		return false
	}
	_, err := os.Stat(dir)
	return errors.Is(err, fs.ErrNotExist)
}

// container is a container of the stand, as `docker compose ps` shows it.
type container struct {
	ID         string      `json:"ID"`
	Name       string      `json:"Name"`
	Service    string      `json:"Service"`
	State      string      `json:"State"`
	Health     string      `json:"Health"`
	ExitCode   int         `json:"ExitCode"`
	Publishers []publisher `json:"Publishers"`
	// Labels are name=value pairs, joined by commas.
	Labels string `json:"Labels"`
}

// publisher is a port of a container: published on URL:PublishedPort, or
// only exposed, with PublishedPort 0.
type publisher struct {
	URL           string `json:"URL"`
	TargetPort    int    `json:"TargetPort"`
	PublishedPort int    `json:"PublishedPort"`
	Protocol      string `json:"Protocol"`
}

// ps returns the containers of services, running or not.
func (c *Command) ps(ctx context.Context,
	services ...string) ([]container, error) {
	args := append([]string{"ps", "--all", "--format", "json"}, services...)
	out, err := c.Output(ctx, args...)
	if err != nil {
		return nil, err
	}
	return parsePS(out)
}

// parsePS reads the output of `docker compose ps --format json`: a JSON
// object a line, as compose 2.21 and later write it.
func parsePS(data []byte) ([]container, error) {
	var all []container
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var c container
		err := dec.Decode(&c)
		if errors.Is(err, io.EOF) {
			return all, nil
		}
		if err != nil {
			return nil, fmt.Errorf("docker compose ps: %w", err)
		}
		all = append(all, c)
	}
}

// waiting is a service that is not ready yet, and why.
type waiting struct {
	service, reason string
}

// wait waits until services of the stand env are ready (see ready). A
// service that exits, or whose health check cannot reach it, fails at
// once; one that is not ready in time fails with the last lines of its
// log.
func (d *Driver) wait(ctx context.Context, c *Command, env *environ.Env,
	services ...string) error {
	timeout := cmp.Or(d.HealthTimeout, DefaultHealthTimeout)
	deadline := time.Now().Add(timeout)
	for {
		containers, err := c.ps(ctx, services...)
		if err != nil {
			return err
		}
		var left []waiting
		for _, s := range services {
			reason, err := d.ready(ctx, c, env, s, containers)
			if err != nil {
				return err
			}
			if reason != "" {
				left = append(left, waiting{s, reason})
			}
		}
		if len(left) == 0 {
			return nil
		}
		if !time.Now().Before(deadline) {
			var errs []error
			for _, w := range left {
				errs = append(errs, failed(ctx, c, w.service,
					fmt.Sprintf("is not ready after %s: %s", timeout, w.reason)))
			}
			return errors.Join(errs...)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(cmp.Or(d.poll, defaultPoll)):
		}
	}
}

// ready returns why service is not ready yet, or "" when it is: its
// containers run and pass their health check of the compose files, and the
// health check of the manifest answers 2xx at the port that the ps of all
// shows published: app.health of the application, the API of the sidecar.
// The error is for a service that will not get ready: it exited, or the
// health check of the manifest has no port to go to.
func (d *Driver) ready(ctx context.Context, c *Command, env *environ.Env,
	service string, all []container) (string, error) {
	var last *container
	for _, ct := range all {
		if ct.Service != service {
			continue
		}
		last = &ct
		switch {
		case ct.State == "exited" || ct.State == "dead":
			return "", failed(ctx, c, service,
				fmt.Sprintf("exited with code %d", ct.ExitCode))
		case ct.State != "running":
			return "the container is " + ct.State, nil
		case ct.Health != "" && ct.Health != "healthy":
			return "its health check is " + ct.Health, nil
		}
	}
	if last == nil {
		return "no container", nil
	}

	m := env.Manifest
	var key, path string
	var port int
	switch service {
	case m.App.Service:
		key, port, path = "app.health", m.App.Port, m.App.Health
	case m.Stend.Service:
		key, port, path = "stend.port", m.Stend.Port, sidecarHealth
	}
	if path == "" {
		return "", nil
	}
	a, ok := last.service().Addr(port)
	if !ok {
		return "", fmt.Errorf("%s: port %d of %s is not published on this "+
			"machine; stend checks it from this machine: publish the port "+
			"in the compose files", key, port, service)
	}
	return d.get(ctx, "http://"+a+"/"+strings.TrimPrefix(path, "/")), nil
}

// get returns why a GET of url does not answer 2xx, or "" when it does.
func (d *Driver) get(ctx context.Context, url string) string {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err.Error()
	}
	client := d.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err.Error()
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "GET " + url + ": " + resp.Status
	}
	return ""
}

// failed returns the error of a service that did not get ready, with the
// last lines of its log.
func failed(ctx context.Context, c *Command, service, what string) error {
	out, err := c.Output(ctx, "logs", "--no-color", "--tail",
		strconv.Itoa(logTail), service)
	var log strings.Builder
	switch text := strings.TrimRight(string(out), "\n"); {
	case err != nil:
		log.WriteString("  (no log: " + err.Error() + ")")
	case strings.TrimSpace(text) == "":
		log.WriteString("  (the log is empty)")
	default:
		for line := range strings.Lines(text) {
			log.WriteString("  " + line)
		}
	}
	return fmt.Errorf("%s %s; the last lines of its log:\n%s", service, what,
		log.String())
}
