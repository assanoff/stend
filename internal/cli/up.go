package cli

// The commands of the stands of a project with .stend/stend.yaml: up, down
// and ps. They find the project from the working directory (-C changes it)
// and run its stands through an environ.Driver, compose on this machine.

import (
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
	"text/tabwriter"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/manifest"
	"github.com/assanoff/stend/internal/stand"
)

// stateIgnore is the .gitignore of .stend/state/: nothing there belongs in
// git.
const stateIgnore = "*\n"

// upCommand is `stend up`.
type upCommand struct {
	Name       string `long:"name" value-name:"NAME" description:"start a copy of the stand named NAME, which runs beside the others"`
	Source     string `long:"source" value-name:"DIR" description:"directory of the application's sources, over the manifest and ~/.stend/config.yaml"`
	FixedPorts bool   `long:"fixed-ports" description:"publish the ports as the compose files write them, not on ephemeral ports of 127.0.0.1"`
	NoCover    bool   `long:"no-cover" description:"build and run the application without coverage"`

	// built skips build.run: the run has just built the sources for another
	// copy of the stand. compose build still gives this copy its images,
	// out of the build cache.
	built bool
}

// downCommand is `stend down`.
type downCommand struct {
	Name    string `long:"name" value-name:"NAME" description:"remove the copy of the stand named NAME, with its own parallel copies"`
	Volumes bool   `short:"v" long:"volumes" description:"also remove the volumes and the state of the stand"`
}

// psCommand is `stend ps`.
type psCommand struct {
	JSON bool `long:"json" description:"print a JSON array of the stands, for scripts"`
}

func (c *upCommand) Execute(args []string) error {
	if err := noMore("up", args); err != nil {
		return err
	}
	return runStands(c.run)
}

func (c *downCommand) Execute(args []string) error {
	if err := noMore("down", args); err != nil {
		return err
	}
	return runStands(c.run)
}

func (c *psCommand) Execute(args []string) error {
	if err := noMore("ps", args); err != nil {
		return err
	}
	return runStands(c.run)
}

// run builds and starts the stand, waits for its health and prints its
// addresses.
func (c *upCommand) run(ctx context.Context, s *stands) error {
	env, err := c.start(ctx, s)
	if err != nil {
		return err
	}
	services, err := s.driver.Services(ctx, env)
	if err != nil {
		return err
	}
	printStand(s.stdout, env.ID()+" is up", env.Manifest, services)
	return nil
}

// start builds and starts the stand, waits for its health and returns it.
func (c *upCommand) start(ctx context.Context,
	s *stands) (*environ.Env, error) {
	if err := environ.CheckName(c.Name); err != nil {
		return nil, err
	}
	m, vars, err := s.project()
	if err != nil {
		return nil, err
	}
	env := s.Env(m, vars, c.Name)
	env.FixedPorts = c.FixedPorts
	env.Cover = env.Cover && !c.NoCover
	if env.Source, err = s.Source(m, vars, c.Source); err != nil {
		return nil, err
	}
	if env.Source != "" {
		fmt.Fprintf(s.stderr, "[INFO] sources: %s\n", env.Source)
	}
	if err := writeStateIgnore(m); err != nil {
		return nil, err
	}
	if !c.built {
		if err := s.build(ctx, env); err != nil {
			return nil, err
		}
	}
	if err := env.SaveStarted(); err != nil {
		return nil, err
	}
	if err := s.driver.Provision(ctx, env); err != nil {
		return nil, err
	}
	return env, nil
}

// run removes the stand, then the copies that stend test --parallel added
// to it (see removeCopies), also when the stand itself is not here.
func (c *downCommand) run(ctx context.Context, s *stands) error {
	env, err := s.find(c.Name)
	if err != nil {
		return err
	}
	up, err := s.exists(ctx, env)
	if err != nil {
		return err
	}
	if up {
		err = c.remove(ctx, s, env)
	} else {
		fmt.Fprintf(s.stdout, "no stand %s here: nothing to remove\n", env.ID())
	}
	return errors.Join(err, c.removeCopies(ctx, s, env))
}

// removeCopies removes the parallel copies of the stand env, <name>--2 and
// up. They are found by the state directories of the project alone, never
// among the containers of Docker, and the driver refuses a stand of another
// checkout: such a copy is left alone with a warning. Without -v a copy that
// has no containers is down already and is passed over; its volumes and
// state wait for -v. A copy that cannot be removed does not keep the others.
func (c *downCommand) removeCopies(ctx context.Context, s *stands,
	env *environ.Env) error {
	names, err := environ.Names(env.Manifest)
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range names {
		if !isCopyOf(name, env.Name) {
			continue
		}
		if ctx.Err() != nil {
			return errors.Join(append(errs, ctx.Err())...)
		}
		sc := s.Env(env.Manifest, env.Vars, name)
		// removing needs no sources: those that cannot be found are left out
		if _, err := s.Started(sc); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", sc.ID(), err))
			continue
		}
		if !c.Volumes {
			// on an error Destroy decides: it also removes a stand whose
			// compose files no longer work
			services, err := s.driver.Services(ctx, sc)
			if err == nil && len(services) == 0 {
				continue
			}
		}
		err := c.remove(ctx, s, sc)
		switch {
		case errors.Is(err, environ.ErrForeign):
			fmt.Fprintf(s.stderr, "[WARN] %v\n", err)
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", sc.ID(), err))
		}
	}
	return errors.Join(errs...)
}

// remove stops and removes the stand env; with -v also its volumes and its
// state directory. Its hold ends (see stands.release).
func (c *downCommand) remove(ctx context.Context, s *stands,
	env *environ.Env) error {
	if err := s.driver.Destroy(ctx, env, c.Volumes); err != nil {
		return err
	}
	if !c.Volumes {
		fmt.Fprintf(s.stdout, "%s is down\n", env.ID())
		s.release(ctx, env.ID())
		return nil
	}
	if err := os.RemoveAll(env.StateDir()); err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return fmt.Errorf("%w; the containers may have written files "+
				"there as another user, such as root: remove %s by hand",
				err, env.StateDir())
		}
		return err
	}
	fmt.Fprintf(s.stdout, "%s is down, its volumes and state removed\n",
		env.ID())
	s.release(ctx, env.ID())
	return nil
}

// run prints the stands of the project, or in the root of a workspace those
// of all its projects.
func (c *psCommand) run(ctx context.Context, s *stands) error {
	if c.JSON {
		return s.psJSON(ctx)
	}
	n := 0
	none, err := s.eachStand(ctx, func(env *environ.Env, dir string,
		services []environ.Service) {
		head := env.ID()
		if dir != "" {
			head += " (" + dir + ")"
		}
		printStand(s.stdout, head, env.Manifest, services)
		n++
	})
	if n == 0 && err == nil {
		_, _ = fmt.Fprintf(s.stdout, "no stand of %s is up\n", none)
	}
	return err
}

// standJSON is a stand in the output of stend ps --json, which scripts read:
// fields are added, never renamed.
type standJSON struct {
	ID      string `json:"id"`   // the compose project
	Name    string `json:"name"` // of the copy, "" for the default stand
	Project string `json:"project"`
	Dir     string `json:"dir"` // of the project, absolute
	// UI and App are the base URLs on this machine of the sidecar, whose
	// UI and API share a port, and of the application; "" when they do not
	// run or their port is not published.
	UI       string        `json:"ui"`
	App      string        `json:"app"`
	Services []serviceJSON `json:"services"`
}

// serviceJSON is a service of a standJSON that has a container.
type serviceJSON struct {
	Name     string     `json:"name"`
	State    string     `json:"state"`     // of Docker: running, exited, ...
	Health   string     `json:"health"`    // "" without a health check
	ExitCode int        `json:"exit_code"` // of an exited container
	Ports    []portJSON `json:"ports"`
}

// portJSON is a port of a serviceJSON published on this machine.
type portJSON struct {
	Port     int    `json:"port"` // in the container
	Protocol string `json:"protocol"`
	Addr     string `json:"addr"` // on this machine, host:port
}

// psJSON prints the stands that run prints as a JSON array, [] without any.
// When some cannot be looked at, it prints the others and returns the error.
func (s *stands) psJSON(ctx context.Context) error {
	found := []standJSON{}
	_, err := s.eachStand(ctx, func(env *environ.Env, _ string,
		services []environ.Service) {
		found = append(found, newStandJSON(env, services))
	})
	if err != nil && len(found) == 0 {
		return err
	}
	enc := json.NewEncoder(s.stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return errors.Join(err, enc.Encode(found))
}

// newStandJSON returns the stand env, which has services, for stend ps
// --json.
func newStandJSON(env *environ.Env, services []environ.Service) standJSON {
	m := env.Manifest
	out := standJSON{ID: env.ID(), Name: env.Name, Project: m.Project,
		Dir: m.Paths.Root}
	// a service without its port has no URL: no error of ps
	out.UI, _ = stand.ServiceURL(env, services, m.Stend.Service, m.Stend.Port)
	out.App, _ = stand.ServiceURL(env, services, m.App.Service, m.App.Port)
	for _, sv := range services {
		ports := []portJSON{}
		for _, p := range sv.Ports {
			ports = append(ports, portJSON{Port: p.Target,
				Protocol: p.Protocol, Addr: p.Addr})
		}
		out.Services = append(out.Services, serviceJSON{Name: sv.Name,
			State: sv.State, Health: sv.Health, ExitCode: sv.ExitCode,
			Ports: ports})
	}
	return out
}

// eachStand calls show for every stand of the project that has containers,
// or in the root of a workspace for those of all its projects; dir is then the
// directory of the project in the workspace, else "". none names what was
// looked at, for a message that nothing is up.
func (s *stands) eachStand(ctx context.Context, show func(env *environ.Env,
	dir string, services []environ.Service)) (none string, err error) {
	paths, err := manifest.Find(s.dir)
	if err == nil {
		m, vars, err := s.Load(paths)
		if err != nil {
			return "", err
		}
		return m.Project, s.projectStands(ctx, m, vars, "", show)
	}
	if !errors.Is(err, manifest.ErrNotFound) {
		return "", err
	}
	// Find takes no project from the root of a workspace: it holds the
	// workspace file and the projects below.
	if !hurl.FileExists(manifest.WorkspaceFile(s.dir)) {
		return "", notFound(err)
	}
	roots, err := findProjects(s.dir)
	if err != nil {
		return "", err
	}
	var errs []error
	for _, root := range roots {
		rel, err := filepath.Rel(s.dir, root)
		if err != nil {
			rel = root
		}
		if err := s.workspaceStands(ctx, root, rel, show); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", rel, err))
		}
	}
	return "the projects here", errors.Join(errs...)
}

// workspaceStands is projectStands of the project in root, dir in the
// workspace.
func (s *stands) workspaceStands(ctx context.Context, root, dir string,
	show func(*environ.Env, string, []environ.Service)) error {
	paths, err := manifest.Find(root)
	if err != nil {
		return err
	}
	m, vars, err := s.Load(paths)
	if err != nil {
		return err
	}
	return s.projectStands(ctx, m, vars, dir, show)
}

// projectStands calls show with dir for the stands of the project m that
// have containers. Stands are found by their state directories
// (environ.Names). A stand whose containers belong to another checkout is
// left out: it is not a stand of this directory.
func (s *stands) projectStands(ctx context.Context, m *manifest.Manifest,
	vars *manifest.Env, dir string,
	show func(*environ.Env, string, []environ.Service)) error {
	names, err := environ.Names(m)
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range names {
		env := s.Env(m, vars, name)
		// ps builds nothing: sources that cannot be found are left out
		if _, err := s.Started(env); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", env.ID(), err))
			continue
		}
		services, err := s.driver.Services(ctx, env)
		switch {
		case errors.Is(err, environ.ErrForeign):
			continue
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", env.ID(), err))
			continue
		case len(services) == 0:
			continue
		}
		show(env, dir, services)
	}
	return errors.Join(errs...)
}

// writeStateIgnore creates .stend/state/ of the project m with a .gitignore
// that keeps it out of git, for projects written by hand. An existing
// .gitignore is left as it is.
func writeStateIgnore(m *manifest.Manifest) error {
	dir := m.Paths.State()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, ".gitignore"),
		os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(stateIgnore)
	return errors.Join(err, f.Close())
}

// findProjects returns the projects below the workspace root dir: the
// directories with .stend/stend.yaml, but none in a hidden directory or
// inside another project.
func findProjects(dir string) ([]string, error) {
	var roots []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry,
		err error) error {
		switch {
		case err != nil && path == dir:
			return err
		case err != nil:
			return nil // a directory that cannot be read holds no project
		case !d.IsDir() || path == dir:
			return nil
		case strings.HasPrefix(d.Name(), "."):
			return filepath.SkipDir
		case hurl.FileExists(manifest.Paths{Root: path}.Manifest()):
			roots = append(roots, path)
			return filepath.SkipDir
		}
		return nil
	})
	return roots, err
}

// row is a line of a stand as up and ps show it.
type row struct {
	name, value string
}

// printStand prints head, then the rows of the stand of the project m that
// has services (see describe).
func printStand(w io.Writer, head string, m *manifest.Manifest,
	services []environ.Service) {
	fmt.Fprintln(w, head)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, r := range describe(m, services) {
		fmt.Fprintf(tw, "  %s\t%s\n", r.name, r.value)
	}
	_ = tw.Flush()
}

// describe returns the rows of a stand: the UI (the sidecar's stend.port)
// and the application (app.port) as URLs, then every service that
// publishes other ports on this machine or does not simply run, with its
// state.
func describe(m *manifest.Manifest, services []environ.Service) []row {
	var ui, app, rest []row
	for _, sv := range services {
		state := stand.ServiceState(sv)
		shown := false
		var ports []string
		for _, p := range sv.Ports {
			tcp := p.Protocol == "tcp"
			switch {
			case tcp && sv.Name == m.Stend.Service && p.Target == m.Stend.Port:
				ui = append(ui, row{"UI", join(state, "http://"+p.Addr)})
				shown = true
			case tcp && sv.Name == m.App.Service && p.Target == m.App.Port:
				app = append(app, row{sv.Name, join(state, "http://"+p.Addr)})
				shown = true
			default:
				ports = append(ports, portText(p))
			}
		}
		if shown {
			state = ""
		}
		if len(ports) > 0 || state != "" {
			rest = append(rest, row{sv.Name,
				join(state, strings.Join(ports, ", "))})
		}
	}
	return slices.Concat(ui, app, rest)
}

// portText shows a published port: 127.0.0.1:49155 (5432), and
// 127.0.0.1:49156 (53/udp) for one that is not TCP.
func portText(p environ.Port) string {
	target := fmt.Sprint(p.Target)
	if p.Protocol != "tcp" {
		target += "/" + p.Protocol
	}
	return p.Addr + " (" + target + ")"
}

// join joins the parts that are not empty by two spaces.
func join(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool {
		return p == ""
	}), "  ")
}
