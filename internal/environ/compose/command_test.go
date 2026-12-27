package compose

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/manifest"
)

// recorder is a Runner that records the commands and answers each of them
// with the same reply.
type recorder struct {
	cmds  []Cmd
	reply reply
}

type reply struct {
	stdout, stderr string
	code           int
	err            error
}

func (r *recorder) run(_ context.Context, c Cmd) (int, error) {
	r.cmds = append(r.cmds, c)
	if c.Stdout != nil {
		_, _ = io.WriteString(c.Stdout, r.reply.stdout)
	}
	if c.Stderr != nil {
		_, _ = io.WriteString(c.Stderr, r.reply.stderr)
	}
	return r.reply.code, r.reply.err
}

// stand returns the default stand of a project in dir.
func stand(dir string) *environ.Env {
	return &environ.Env{
		Manifest: &manifest.Manifest{
			Paths:    manifest.Paths{Root: dir},
			Project:  "orders-api",
			EnvFiles: []string{".env", "/etc/stend/shared.env"},
			Compose: manifest.Compose{
				Files: []string{"docker-compose.yml", ".stend/compose.yml"},
				Env:   map[string]string{"DOCKERFILE": "Dockerfile.local"},
			},
		},
		Environ: []string{"PATH=/usr/bin", "HOME=/home/user"},
	}
}

func TestNew_Args(t *testing.T) {
	env := stand("/src/orders-api")
	c, err := New(env, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"compose",
		"--project-name", "stend-orders-api",
		"--project-directory", "/src/orders-api",
		"--file", "/src/orders-api/docker-compose.yml",
		"--file", "/src/orders-api/.stend/compose.yml",
		"--env-file", "/src/orders-api/.env",
		"--env-file", "/etc/stend/shared.env",
		"up", "-d",
	}
	if got := c.args("up", "-d"); !slices.Equal(got, want) {
		t.Errorf("Args:\n got %q\nwant %q", got, want)
	}

	env.Name = "copy-2"
	c, err = New(env, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Project != "stend-orders-api_copy-2" {
		t.Errorf("project of a copy = %q, want stend-orders-api_copy-2", c.Project)
	}
	if got := c.args()[2]; got != "stend-orders-api_copy-2" {
		t.Errorf("--project-name %q, want stend-orders-api_copy-2", got)
	}
}

func TestNew_BadName(t *testing.T) {
	for _, name := range []string{"Copy", "copy_2", "-copy", "a b"} {
		env := stand(t.TempDir())
		env.Name = name
		_, err := New(env, nil)
		if err == nil || !strings.Contains(err.Error(), "--name") {
			t.Errorf("name %q: err = %v, want an error about --name", name, err)
		}
	}
}

func TestNew_DefaultFiles(t *testing.T) {
	tests := []struct {
		name  string
		files []string
		want  []string
	}{
		{
			name:  "compose.yaml",
			files: []string{"compose.yaml"},
			want:  []string{"compose.yaml"},
		},
		{
			name:  "compose order",
			files: []string{"docker-compose.yaml", "docker-compose.yml", "compose.yml"},
			want:  []string{"compose.yml"},
		},
		{
			name:  "with an override",
			files: []string{"docker-compose.yml", "docker-compose.override.yml"},
			want:  []string{"docker-compose.yml", "docker-compose.override.yml"},
		},
		{
			name: "override of another name",
			files: []string{"compose.yml", "docker-compose.override.yaml",
				"compose.override.yaml"},
			want: []string{"compose.yml", "compose.override.yaml"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, f := range tt.files {
				writeFile(t, filepath.Join(dir, f), "services: {}\n")
			}
			env := stand(dir)
			env.Manifest.Compose.Files = nil
			c, err := New(env, nil)
			if err != nil {
				t.Fatal(err)
			}
			var want []string
			for _, f := range tt.want {
				want = append(want, filepath.Join(dir, f))
			}
			if !slices.Equal(c.Files, want) {
				t.Errorf("Files = %q, want %q", c.Files, want)
			}
		})
	}
}

func TestNew_NoComposeFile(t *testing.T) {
	dir := t.TempDir()
	// a directory with the name of a compose file is not a compose file
	if err := os.Mkdir(filepath.Join(dir, "compose.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "compose.override.yml"), "services: {}\n")
	env := stand(dir)
	env.Manifest.Compose.Files = nil
	_, err := New(env, nil)
	want := ".stend/stend.yaml: compose.files: not set, and " + dir +
		" has none of compose.yaml, compose.yml, docker-compose.yml, docker-compose.yaml"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v\nwant %s", err, want)
	}
}

func TestRequiresSource(t *testing.T) {
	const file = "docker-compose.yml"
	tests := []struct {
		name, body string
		env        map[string]string // compose.env
		want       bool
	}{
		{name: "message", want: true,
			body: "context: ${STEND_SOURCE:?STEND_SOURCE is missing}\n"},
		{name: "in a string", want: true,
			body: "a: 1\nbin: \"${STEND_SOURCE?}/bin\"  # the binary\n"},
		{name: "default", body: "context: ${STEND_SOURCE:-.}\n"},
		{name: "plain", body: "context: ${STEND_SOURCE}\n"},
		{name: "other variable", body: "context: ${STEND_SOURCES:?x}\n"},
		{name: "comment", body: "  # ${STEND_SOURCE:?x}\n"},
		{name: "escaped", body: "command: $${STEND_SOURCE:?x}\n"},
		{name: "compose.env", body: "context: ${STEND_SOURCE:?x}\n",
			env: map[string]string{"STEND_SOURCE": "/src"}},
		{name: "no file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			if tt.body != "" {
				err := os.WriteFile(filepath.Join(root, file),
					[]byte(tt.body), 0o644)
				if err != nil {
					t.Fatal(err)
				}
			}
			m := &manifest.Manifest{Paths: manifest.Paths{Root: root},
				Compose: manifest.Compose{Files: []string{file},
					Env: tt.env}}
			if got := RequiresSource(m); got != tt.want {
				t.Errorf("RequiresSource = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEnv(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"COMPOSE_FILE=other.yml",
		"COMPOSE_PROJECT_NAME=other",
		"COMPOSE_ENV_FILES=other.env",
		"COMPOSE_DISABLE_ENV_FILE=0",
		"COMPOSE_PROFILES=debug",
		"DOCKERFILE=Dockerfile",
		"HOME=/home/user",
	}
	env := stand("/src/orders-api")
	env.Environ = base
	c, err := New(env, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"PATH=/usr/bin",
		"COMPOSE_PROFILES=debug",
		"HOME=/home/user",
		"COMPOSE_PROJECT_NAME=stend-orders-api",
		"DOCKERFILE=Dockerfile.local",
	}
	if got := c.env(); !slices.Equal(got, want) {
		t.Errorf("Env with env files:\n got %q\nwant %q", got, want)
	}

	// without env files compose must not read .env by itself
	c.EnvFiles = nil
	want = []string{
		"PATH=/usr/bin",
		"COMPOSE_PROFILES=debug",
		"HOME=/home/user",
		"COMPOSE_DISABLE_ENV_FILE=1",
		"COMPOSE_PROJECT_NAME=stend-orders-api",
		"DOCKERFILE=Dockerfile.local",
	}
	if got := c.env(); !slices.Equal(got, want) {
		t.Errorf("Env without env files:\n got %q\nwant %q", got, want)
	}
	if args := c.args("config"); slices.Contains(args, "--env-file") {
		t.Errorf("Args without env files: %q", args)
	}
}

func TestEnv_Source(t *testing.T) {
	env := stand("/tests")
	env.Source = "/src/orders-api"
	c, err := New(env, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.env(); !slices.Contains(got, "STEND_SOURCE=/src/orders-api") {
		t.Errorf("Env lacks the source: %q", got)
	}
	if _, ok := env.Manifest.Compose.Env[environ.SourceVar]; ok {
		t.Errorf("New changed compose.env of the manifest")
	}

	// compose.env wins
	env.Manifest.Compose.Env = map[string]string{environ.SourceVar: "/elsewhere"}
	if c, err = New(env, nil); err != nil {
		t.Fatal(err)
	}
	if got := c.env(); !slices.Contains(got, "STEND_SOURCE=/elsewhere") {
		t.Errorf("Env with compose.env %s: %q", environ.SourceVar, got)
	}

	// without a source, and without compose.env
	env.Source, env.Manifest.Compose.Env = "", nil
	if c, err = New(env, nil); err != nil {
		t.Fatal(err)
	}
	for _, kv := range c.env() {
		if strings.HasPrefix(kv, environ.SourceVar+"=") {
			t.Errorf("Env without a source has %s", kv)
		}
	}
}

func TestEnv_ProcessEnvironment(t *testing.T) {
	t.Setenv("STEND_COMPOSE_TEST", "yes")
	env := stand("/src/orders-api")
	env.Environ = nil
	env.Manifest.Compose.Env = nil
	c, err := New(env, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := c.env()
	if !slices.Contains(got, "STEND_COMPOSE_TEST=yes") {
		t.Errorf("Env without Environ lacks the process environment: %q", got)
	}
	if !slices.Contains(got, "COMPOSE_PROJECT_NAME=stend-orders-api") {
		t.Errorf("Env lacks COMPOSE_PROJECT_NAME: %q", got)
	}
}

func TestRun(t *testing.T) {
	r := &recorder{reply: reply{stdout: "started\n"}}
	c, err := New(stand("/src/orders-api"), r.run)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	in := strings.NewReader("input")
	err = c.Run(context.Background(),
		environ.Stdio{Stdin: in, Stdout: &out, Stderr: io.Discard}, "up", "-d")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.cmds) != 1 {
		t.Fatalf("ran %d commands, want 1", len(r.cmds))
	}
	got := r.cmds[0]
	if got.Name != "docker" {
		t.Errorf("Name = %q, want docker", got.Name)
	}
	if want := c.args("up", "-d"); !slices.Equal(got.Args, want) {
		t.Errorf("Args = %q, want %q", got.Args, want)
	}
	if want := c.env(); !slices.Equal(got.Env, want) {
		t.Errorf("Env = %q, want %q", got.Env, want)
	}
	if got.Stdin != in || got.Stderr != io.Discard {
		t.Errorf("streams are not passed through")
	}
	if out.String() != "started\n" {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestOutput(t *testing.T) {
	r := &recorder{reply: reply{stdout: "127.0.0.1:49153\n", stderr: "a warning"}}
	c, err := New(stand("/src/orders-api"), r.run)
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.Output(context.Background(), "port", "app", "8080")
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "127.0.0.1:49153\n" {
		t.Errorf("Output = %q", out)
	}
	args := r.cmds[0].Args
	if tail := args[len(args)-3:]; !slices.Equal(tail, []string{"port", "app", "8080"}) {
		t.Errorf("Args end in %q", tail)
	}
}

func TestConfig(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := &recorder{reply: reply{stdout: string(data)}}
	c, err := New(stand("/project"), r.run)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := c.Config(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := c.args("config", "--format", "json"); !slices.Equal(r.cmds[0].Args, want) {
		t.Errorf("Args = %q, want %q", r.cmds[0].Args, want)
	}

	ingress := func(target int, protocol string) Port {
		return Port{Target: target, Protocol: protocol}
	}
	started := Dependency{Condition: "service_started", Required: true}
	services := map[string]Service{
		"app": {
			Build:         &Build{},
			ContainerName: "orders-app",
			Ports: []Port{
				ingress(8080, "tcp"),
				ingress(9000, "udp"),
				ingress(9001, "udp"),
				ingress(3000, "tcp"),
				ingress(80, "tcp"),
			},
			Networks: map[string]*Attachment{"backend": nil, "ext": nil},
			DependsOn: map[string]Dependency{
				"postgres": {Condition: "service_healthy", Required: true},
				"rabbitmq": started,
			},
			Volumes: []Mount{
				{Type: "volume", Source: "data"},
				{Type: "bind", Source: "/project/x", ReadOnly: true},
				{Type: "volume", Source: "extvol"},
			},
			Environment: map[string]string{
				"DB_HOST": "postgres", "EMPTY": "", "SECRET": "s3",
			},
		},
		"postgres": {
			Image:         "postgres:16",
			ContainerName: "fixed_pg",
			Networks: map[string]*Attachment{
				"backend": {Aliases: []string{"db"}},
			},
			Volumes:     []Mount{{Type: "volume", Source: "pgdata"}},
			Healthcheck: &Healthcheck{},
		},
		"rabbitmq": {
			Image:    "rabbitmq:3",
			Ports:    []Port{ingress(5672, "tcp")},
			Networks: map[string]*Attachment{"default": nil},
		},
		"worker": {
			Image:       "busybox",
			NetworkMode: "service:app",
			DependsOn:   map[string]Dependency{"app": started},
		},
	}
	if len(cfg.Services) != len(services) {
		t.Errorf("services %v, want %d", slices.Sorted(maps.Keys(cfg.Services)),
			len(services))
	}
	for name, want := range services {
		if got := cfg.Services[name]; !reflect.DeepEqual(got, want) {
			t.Errorf("service %s:\n got %+v\nwant %+v", name, got, want)
		}
	}
	networks := map[string]Resource{
		"backend": {Name: "orders-net"},
		"default": {Name: "orders-api_default"},
		"ext":     {Name: "shared", External: true},
	}
	if !reflect.DeepEqual(cfg.Networks, networks) {
		t.Errorf("Networks:\n got %+v\nwant %+v", cfg.Networks, networks)
	}
	volumes := map[string]Resource{
		"data":   {Name: "orders-data"},
		"extvol": {Name: "extvol", External: true},
		"pgdata": {Name: "orders-api_pgdata"},
	}
	if !reflect.DeepEqual(cfg.Volumes, volumes) {
		t.Errorf("Volumes:\n got %+v\nwant %+v", cfg.Volumes, volumes)
	}
}

func TestConfig_BadOutput(t *testing.T) {
	r := &recorder{reply: reply{stdout: "services:\n  app: {}\n"}}
	c, err := New(stand("/project"), r.run)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Config(context.Background())
	if err == nil || !strings.HasPrefix(err.Error(), "docker compose config: ") {
		t.Errorf("err = %v, want an error of docker compose config", err)
	}
}

func TestRun_Failure(t *testing.T) {
	stderr := "service \"app\" refers to undefined network nope: " +
		"invalid compose project\n"
	r := &recorder{reply: reply{stderr: stderr, code: 15}}
	c, err := New(stand("/project"), r.run)
	if err != nil {
		t.Fatal(err)
	}

	// the error of a query carries compose's stderr
	_, err = c.Config(context.Background())
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("err = %v, want an *Error", err)
	}
	if e.Code != 15 || e.Cmd != "docker compose config" {
		t.Errorf("Error = %+v", e)
	}
	want := "docker compose config: service \"app\" refers to undefined " +
		"network nope: invalid compose project"
	if err.Error() != want {
		t.Errorf("err = %q\nwant %q", err, want)
	}

	// stderr shown to the user is not repeated in the error
	err = c.Run(context.Background(), environ.Stdio{Stderr: io.Discard}, "up", "-d")
	if err == nil || err.Error() != "docker compose up: exit status 15" {
		t.Errorf("err = %v, want docker compose up: exit status 15", err)
	}
}

func TestRun_NotRun(t *testing.T) {
	r := &recorder{reply: reply{code: -1, err: errors.New("boom")}}
	c, err := New(stand("/project"), r.run)
	if err != nil {
		t.Fatal(err)
	}
	err = c.Run(context.Background(), environ.Stdio{}, "up", "-d")
	if err == nil || err.Error() != "docker compose up: boom" {
		t.Errorf("err = %v, want docker compose up: boom", err)
	}

	r.reply.err = &exec.Error{Name: "docker", Err: exec.ErrNotFound}
	err = c.Run(context.Background(), environ.Stdio{}, "up", "-d")
	if !errors.Is(err, ErrNoDocker) {
		t.Errorf("err = %v, want ErrNoDocker", err)
	}
}

func TestCheckVersion(t *testing.T) {
	notAvailable := "docker compose is not available (%s): stend needs " +
		"compose 2.24 or later"
	tests := []struct {
		name    string
		reply   reply
		want    string
		wantErr string
	}{
		{name: "current", reply: reply{stdout: "5.8.1\n"}, want: "5.8.1"},
		{name: "oldest", reply: reply{stdout: "v2.24.0\n"}, want: "v2.24.0"},
		{
			name:  "desktop",
			reply: reply{stdout: "2.24.6-desktop.1\n"},
			want:  "2.24.6-desktop.1",
		},
		{
			name:    "too old",
			reply:   reply{stdout: "2.23.3\n"},
			wantErr: "docker compose 2.23.3 is too old: stend needs compose 2.24 or later",
		},
		{
			name:    "version 1",
			reply:   reply{stdout: "1.29.2\n"},
			wantErr: "docker compose 1.29.2 is too old: stend needs compose 2.24 or later",
		},
		{
			name:    "not a version",
			reply:   reply{stdout: "compose\n"},
			wantErr: `docker compose version "compose": want a version like 2.24.0`,
		},
		{
			name: "no compose plugin",
			reply: reply{code: 1, stderr: "docker: unknown command: " +
				"docker compose\n\nRun 'docker --help' for more information\n"},
			wantErr: strings.Replace(notAvailable, "%s",
				"docker: unknown command: docker compose", 1),
		},
		{
			name:  "no stderr",
			reply: reply{code: 1},
			wantErr: strings.Replace(notAvailable, "%s",
				"docker compose version: exit status 1", 1),
		},
		{
			name:    "no docker",
			reply:   reply{code: -1, err: exec.ErrNotFound},
			wantErr: "docker not found: stend needs Docker with compose 2.24 or later",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &recorder{reply: tt.reply}
			c, err := New(stand("/project"), r.run)
			if err != nil {
				t.Fatal(err)
			}
			got, err := c.CheckVersion(context.Background())
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Errorf("err = %v\nwant %s", err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("CheckVersion = %q, %v; want %q", got, err, tt.want)
			}
			want := []string{"compose", "version", "--short"}
			if !slices.Equal(r.cmds[0].Args, want) {
				t.Errorf("Args = %q, want %q", r.cmds[0].Args, want)
			}
		})
	}
}

// TestCheckVersion_NoDocker runs the real Runner on a PATH without docker.
func TestCheckVersion_NoDocker(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	c, err := New(stand("/project"), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.CheckVersion(context.Background())
	if !errors.Is(err, ErrNoDocker) || err.Error() != ErrNoDocker.Error() {
		t.Errorf("err = %v, want ErrNoDocker alone", err)
	}
}

func TestServerArch(t *testing.T) {
	tests := []struct {
		name    string
		reply   reply
		want    string
		wantErr string
	}{
		{name: "amd64", reply: reply{stdout: "amd64\n"}, want: "amd64"},
		{name: "arm64", reply: reply{stdout: "arm64"}, want: "arm64"},
		{
			name:    "empty",
			reply:   reply{stdout: "\n"},
			wantErr: "docker version: the Docker server did not name its architecture",
		},
		{
			name: "no daemon",
			reply: reply{code: 1, stderr: "Cannot connect to the Docker " +
				"daemon at unix:///var/run/docker.sock.\n"},
			wantErr: "docker version: Cannot connect to the Docker daemon at " +
				"unix:///var/run/docker.sock.",
		},
		{
			name:    "no docker",
			reply:   reply{code: -1, err: exec.ErrNotFound},
			wantErr: "docker version: " + ErrNoDocker.Error(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &recorder{reply: tt.reply}
			c, err := New(stand("/project"), r.run)
			if err != nil {
				t.Fatal(err)
			}
			got, err := c.ServerArch(context.Background())
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Errorf("err = %v\nwant %s", err, tt.wantErr)
				}
			} else if err != nil || got != tt.want {
				t.Errorf("ServerArch = %q, %v; want %q", got, err, tt.want)
			}
			want := []string{"version", "--format", "{{.Server.Arch}}"}
			if r.cmds[0].Name != "docker" || !slices.Equal(r.cmds[0].Args, want) {
				t.Errorf("command = %s %q, want docker %q",
					r.cmds[0].Name, r.cmds[0].Args, want)
			}
		})
	}
}

func TestServerVersion(t *testing.T) {
	r := &recorder{reply: reply{stdout: "29.10.1\n"}}
	c, err := New(stand("/project"), r.run)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.ServerVersion(context.Background())
	if err != nil || got != "29.10.1" {
		t.Errorf("ServerVersion = %q, %v; want 29.10.1", got, err)
	}
	want := []string{"version", "--format", "{{.Server.Version}}"}
	if !slices.Equal(r.cmds[0].Args, want) {
		t.Errorf("args %q, want %q", r.cmds[0].Args, want)
	}

	r.reply = reply{stdout: " \n"}
	_, err = c.ServerVersion(context.Background())
	want0 := "docker version: the Docker server did not name its version"
	if err == nil || err.Error() != want0 {
		t.Errorf("err = %v, want %s", err, want0)
	}
}

func TestExec(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code, err := Exec(context.Background(), Cmd{
		Name:   "sh",
		Args:   []string{"-c", `read in; echo "$in $GREETING"; echo oops >&2; exit 3`},
		Env:    []string{"GREETING=hello"},
		Stdin:  strings.NewReader("stend\n"),
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err != nil || code != 3 {
		t.Fatalf("Exec = %d, %v; want 3, nil", code, err)
	}
	if stdout.String() != "stend hello\n" || stderr.String() != "oops\n" {
		t.Errorf("stdout %q, stderr %q", stdout.String(), stderr.String())
	}

	code, err = Exec(context.Background(), Cmd{Name: "sh", Args: []string{"-c", "true"}})
	if err != nil || code != 0 {
		t.Errorf("Exec of true = %d, %v", code, err)
	}

	_, err = Exec(context.Background(), Cmd{Name: "stend-no-such-command"})
	if !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("Exec of a missing command: err = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = Exec(ctx, Cmd{Name: "sh", Args: []string{"-c", "sleep 10"}})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Exec with a canceled context: err = %v", err)
	}

	// a process that outlives the canceled program keeps its output open,
	// as compose does when docker is killed
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	var out bytes.Buffer
	time.AfterFunc(100*time.Millisecond, cancel)
	began := time.Now()
	_, err = Exec(ctx, Cmd{Name: "sh", Args: []string{"-c", "sleep 5 & wait"},
		Stdout: &out})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Exec of a program with a child left: err = %v", err)
	}
	if elapsed := time.Since(began); elapsed > 3*time.Second {
		t.Errorf("Exec waited %v for the output of the child left", elapsed)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
