// Package stand finds the stand of a project on this machine as stend up
// started it, and the services and the sidecar of a stand that is up. The
// commands of a stand and the server look a stand up here, the same way.
package stand

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/environ/compose"
	"github.com/assanoff/stend/internal/manifest"
)

// ErrNotUp is a stand that is not up, or a service of it that has no
// container or does not run: stend up starts it. The errors of
// LiveServices, RunningService, ServiceURL and SidecarURL about such a
// stand match it with errors.Is; their messages name the stand and the
// command that starts it.
var ErrNotUp = errors.New("the stand is not up")

// notUpError is an ErrNotUp with its message.
type notUpError string

func (e notUpError) Error() string { return string(e) }

// Is makes a notUpError match ErrNotUp.
func (e notUpError) Is(target error) bool { return target == ErrNotUp }

// notUpf returns an ErrNotUp with the message of format and args.
func notUpf(format string, args ...any) error {
	return notUpError(fmt.Sprintf(format, args...))
}

// Loader loads the manifests of projects and their stands, as stend up
// started them. The zero Loader expands the variables of a manifest from
// the environment of this process and reads config.yaml of manifest.Home.
type Loader struct {
	// Environ is the environment the variables of a manifest are expanded
	// from, which the commands stend runs for a stand get too (see
	// environ.Env.Environ): the environment stend was started with, before
	// it loaded ./.env. Nil is the environment of this process.
	Environ []string
	// Home is stend's home directory, whose config.yaml names the sources
	// of projects on this machine; "" is manifest.Home().
	Home string
}

// Open returns the stand name, "" for the default stand, of the project of
// dir, the project directory or a directory below it, to work on a stand
// that may be up, as stend up started it (see Started). A directory
// without a project is a manifest.ErrNotFound; the other errors are those
// of a name that is not one of a stand, of a manifest that does not load,
// and of the record of stend up that cannot be read.
func (l Loader) Open(dir, name string) (*environ.Env, error) {
	if err := environ.CheckName(name); err != nil {
		return nil, err
	}
	paths, err := manifest.Find(dir)
	if err != nil {
		return nil, err
	}
	m, vars, err := l.Load(paths)
	if err != nil {
		return nil, err
	}
	env := l.Env(m, vars, name)
	// A stand that is up needs no sources, so why they are not found is not
	// told here.
	if _, err := l.Started(env); err != nil {
		return nil, err
	}
	return env, nil
}

// ProjectRef is a project as the history records it, EnsureProject of
// internal/history taking its fields.
type ProjectRef struct {
	// Name is the project of the manifest; without one, the name of Dir.
	Name string
	// Dir is the directory that holds .stend/ of the manifest; without
	// one, the directory tested.
	Dir string
	// Manifest tells whether Dir has .stend/stend.yaml.
	Manifest bool
}

// NoManifest returns the project of the directory dir tested without
// .stend/stend.yaml: dir itself, named after it.
func NoManifest(dir string) ProjectRef {
	return ProjectRef{Name: filepath.Base(dir), Dir: dir}
}

// ProjectOf returns the project of the history that the directory dir is,
// as stend suite records it: the project of the manifest found from dir
// upwards, with the directory that holds .stend/; without one, dir itself,
// named after it. The manifest is only loaded, for its project: its
// variables are not expanded. stend project add and the API of stend
// server register projects this way.
func ProjectOf(dir string) (ProjectRef, error) {
	fi, err := os.Stat(dir)
	if err != nil {
		return ProjectRef{}, err
	}
	if !fi.IsDir() {
		return ProjectRef{}, fmt.Errorf("%s is not a directory", dir)
	}
	paths, err := manifest.Find(dir)
	if errors.Is(err, manifest.ErrNotFound) {
		return NoManifest(dir), nil
	}
	if err != nil {
		return ProjectRef{}, err
	}
	m, err := manifest.Load(paths)
	if err != nil {
		return ProjectRef{}, err
	}
	return ProjectRef{Name: m.Project, Dir: paths.Root, Manifest: true}, nil
}

// Load loads the manifest of the project at paths, its variables expanded
// from Environ.
func (l Loader) Load(paths manifest.Paths) (*manifest.Manifest, *manifest.Env, error) {
	m, err := manifest.Load(paths)
	if err != nil {
		return nil, nil, err
	}
	vars, err := m.Expand(l.Lookup)
	if err != nil {
		return nil, nil, err
	}
	return m, vars, nil
}

// Lookup looks a variable up in Environ: the first of the name wins.
func (l Loader) Lookup(name string) (string, bool) {
	if l.Environ == nil {
		return os.LookupEnv(name)
	}
	for _, kv := range l.Environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			return v, true
		}
	}
	return "", false
}

// Env returns the stand name of the project m; "" is the default stand.
// Coverage is on when the manifest has it.
func (l Loader) Env(m *manifest.Manifest, vars *manifest.Env, name string) *environ.Env {
	return &environ.Env{
		Manifest: m,
		Vars:     vars,
		Name:     name,
		Cover:    m.Coverage != nil,
		Environ:  l.Environ,
	}
}

// Started sets the sources, the ports and the coverage of the stand env as
// stend up started it, with its flags: compose gets the same STEND_SOURCE,
// and the coverage report the same sources. A stand that no stend up
// started keeps the coverage of the manifest and gets the sources it
// names, when they are found: srcErr tells why they are not. The error is
// for the record of stend up that cannot be read.
func (l Loader) Started(env *environ.Env) (srcErr, err error) {
	ok, err := env.LoadStarted()
	if err != nil || ok {
		return nil, err
	}
	env.Source, srcErr = l.Source(env.Manifest, env.Vars, "")
	return srcErr, nil
}

// Source returns the directory of the application's sources (see
// manifest.SourceDir); flag is --source, relative to the working
// directory. Only build.run and compose files that require STEND_SOURCE
// (compose.RequiresSource) need them: a project with neither that names them
// nowhere gets "". So does one whose variables vars, or the environment, give
// the compose files a STEND_SOURCE.
func (l Loader) Source(m *manifest.Manifest, vars *manifest.Env, flag string) (string, error) {
	home := l.Home
	if home == "" {
		var err error
		if home, err = manifest.Home(); err != nil {
			return "", err
		}
	}
	cfg, err := manifest.LoadConfig(home)
	if err != nil {
		return "", err
	}
	named := flag != "" || m.Source != (manifest.Source{}) ||
		cfg.Sources[m.Project] != ""
	if !named && len(m.Build.Run) == 0 {
		set := ""
		if vars != nil {
			set, _ = vars.Lookup(environ.SourceVar)
		}
		if set != "" || !compose.RequiresSource(m) {
			return "", nil
		}
	}
	return m.SourceDir(flag, cfg)
}

// SidecarURL returns the base URL on this machine of the API and the UI of
// the sidecar of the stand env, which is up: the address of the port
// stend.port of the service stend.service. The port is looked up now: it
// may change when the container starts again. A stand of another checkout
// is an environ.ErrForeign, one whose sidecar does not run an ErrNotUp.
func SidecarURL(ctx context.Context, d environ.Driver, env *environ.Env) (string, error) {
	services, err := LiveServices(ctx, d, env)
	if err != nil {
		return "", err
	}
	m := env.Manifest
	return ServiceURL(env, services, m.Stend.Service, m.Stend.Port)
}

// LiveServices returns the services of the stand env that have a
// container; a stand without any is an ErrNotUp that says how to start it.
func LiveServices(ctx context.Context, d environ.Driver, env *environ.Env) ([]environ.Service, error) {
	services, err := d.Services(ctx, env)
	if err != nil {
		return nil, err
	}
	if len(services) == 0 {
		return nil, notUpf("the stand %s is not up: %s starts it",
			env.ID(), upHint(env))
	}
	return services, nil
}

// RunningService returns the service name of the stand env from its
// services, and an ErrNotUp when it has no container or does not run.
func RunningService(env *environ.Env, services []environ.Service, name string) (environ.Service, error) {
	i := slices.IndexFunc(services, func(sv environ.Service) bool {
		return sv.Name == name
	})
	switch {
	case i < 0:
		return environ.Service{}, notUpf("%s of the stand %s has no container: %s starts it",
			name, env.ID(), upHint(env))
	case services[i].State != "running":
		return environ.Service{}, notUpf("%s of the stand %s is %s: %s starts it again",
			name, env.ID(), ServiceState(services[i]), upHint(env))
	}
	return services[i], nil
}

// CheckDirs returns an error when the running service sv of the stand env
// has other directories of the project than are there now: it would run the
// tests that were there when it started.
func CheckDirs(env *environ.Env, sv environ.Service) error {
	if len(sv.Replaced) == 0 {
		return nil
	}
	return fmt.Errorf("%s/ of the project replaced since the stand %s "+
		"started, and %s still has the old state: %s takes the new one",
		strings.Join(sv.Replaced, "/, "), env.ID(), sv.Name, upHint(env))
}

// ServiceURL returns the URL on this machine of the TCP port of the
// running service name of the stand env, from its services: the port is
// published where Docker put it when the container last started.
func ServiceURL(env *environ.Env, services []environ.Service, name string, port int) (string, error) {
	sv, err := RunningService(env, services, name)
	if err != nil {
		return "", err
	}
	if addr, ok := sv.Addr(port); ok {
		return "http://" + addr, nil
	}
	return "", fmt.Errorf("the port %d of %s of the stand %s is not published on this machine: publish it in the compose files",
		port, name, env.ID())
}

// ServiceState returns the state of a service that does not simply run:
// "exited (2)", "unhealthy", "created"; "" for a running service that is
// healthy or has no health check.
func ServiceState(sv environ.Service) string {
	switch {
	case sv.State == "exited":
		return fmt.Sprintf("exited (%d)", sv.ExitCode)
	case sv.State != "running":
		return sv.State
	case sv.Health != "" && sv.Health != "healthy":
		return sv.Health
	}
	return ""
}

// upHint returns the command that starts the stand env.
func upHint(env *environ.Env) string {
	return "stend " + strings.Join(UpArgs("", env.Name), " ")
}

// UpArgs returns the arguments of stend that start the stand name ("": the
// default one) of the project in dir: -C <dir> up [--name N], with the
// defaults of stend up; up [--name N] in the working directory for dir "".
func UpArgs(dir, name string) []string {
	var args []string
	if dir != "" {
		args = []string{"-C", dir}
	}
	args = append(args, "up")
	if name != "" {
		args = append(args, "--name", name)
	}
	return args
}
