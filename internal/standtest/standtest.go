//go:build docker

// Package standtest makes stands with real Docker for the integration tests
// of stend, behind the build tag docker (make test-docker). A stand is made
// of the fixture of internal/environ/compose, testdata/orders-api: a small
// service with PostgreSQL that charges orders at a payments service stubbed
// by the mock engine. The stend binary of this checkout starts, tests and
// removes it, and its sidecar runs an image of stend built from the same
// checkout, stend-test:<random>, which Main removes when the tests end.
//
// Every project is a copy of the fixture named orders-api-<random>, so each
// of its stands is a compose project of its own, stend-orders-api-<random>
// with _<copy> for a copy, with ephemeral ports, and is removed when its
// test ends, also when the test fails. Nothing else on the machine is
// touched.
package standtest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Timeout bounds one command of stend, docker or git.
const Timeout = 10 * time.Minute

// ProjectLabel is the label of the compose project on its containers,
// networks, volumes and built images.
const ProjectLabel = "com.docker.compose.project"

// fixture is the project every stand is made of, in the module.
const fixture = "internal/environ/compose/testdata/orders-api"

// Build is what Setup builds once for the tests of a package.
type Build struct {
	// Bin is the stend binary of this checkout.
	Bin string
	// Image is the image of stend the sidecars run, stend-test:<random>.
	Image string
	// Dir is the working directory of the commands, an empty one: no
	// compose file or .env is read there.
	Dir string
	// fixture is the directory of the fixture.
	fixture string
}

var (
	setupOnce sync.Once
	setupErr  error
	build     Build
	// tmpDir holds the binary and the context of the image.
	tmpDir string
	// image is the image once it is built, for Main to remove.
	image string
)

// Main runs the tests of m, removes the image and the files Setup made, and
// exits with the code of the tests: the TestMain of a package of
// integration tests.
func Main(m *testing.M) {
	code := m.Run()
	if image != "" {
		out, err := Docker(context.Background(), "image", "rm", image)
		if err != nil {
			fmt.Fprintf(os.Stderr, "remove the image %s: %v\n%s", image,
				err, out)
		}
	}
	if tmpDir != "" {
		_ = os.RemoveAll(tmpDir)
	}
	os.Exit(code)
}

// Setup builds the stend binary of this checkout and its image, tagged
// stend-test:<random>, from Dockerfile.local, once, and returns them; it
// fails the test when they cannot be built.
func Setup(t *testing.T) Build {
	t.Helper()
	setupOnce.Do(func() { setupErr = setup() })
	if setupErr != nil {
		t.Fatal(setupErr)
	}
	return build
}

func setup() error {
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	root, err := moduleRoot(ctx)
	if err != nil {
		return err
	}
	if tmpDir, err = os.MkdirTemp("", "stend-docker-"); err != nil {
		return err
	}
	b := Build{Dir: filepath.Join(tmpDir, "empty"),
		Bin: filepath.Join(tmpDir, "stend"), fixture: filepath.Join(root,
			filepath.FromSlash(fixture))}
	if err := os.Mkdir(b.Dir, 0o755); err != nil {
		return err
	}
	build.Dir = b.Dir // the directory of Docker from here on
	if err := goBuild(ctx, root, b.Bin); err != nil {
		return err
	}
	arch, err := Docker(ctx, "version", "--format", "{{.Server.Arch}}")
	if err != nil {
		return fmt.Errorf("docker version: %w\n%s", err, arch)
	}
	imageDir := filepath.Join(tmpDir, "image")
	err = goBuild(ctx, root, filepath.Join(imageDir, "build", "stend"),
		"GOOS=linux", "GOARCH="+strings.TrimSpace(arch), "CGO_ENABLED=0")
	if err != nil {
		return err
	}
	tag := "stend-test:" + Random()
	out, err := Docker(ctx, "build", "--quiet", "--file",
		filepath.Join(root, "Dockerfile.local"), "--tag", tag, imageDir)
	if err != nil {
		return fmt.Errorf("docker build: %w\n%s", err, out)
	}
	image, b.Image = tag, tag
	build = b
	return nil
}

// moduleRoot returns the directory of the module of the tests: go test runs
// them in the directory of their package.
func moduleRoot(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "go", "env", "GOMOD").Output()
	if err != nil {
		return "", fmt.Errorf("go env GOMOD: %w", err)
	}
	mod := strings.TrimSpace(string(out))
	if mod == "" || mod == os.DevNull {
		return "", errors.New("the tests run outside the module of stend")
	}
	return filepath.Dir(mod), nil
}

// goBuild builds stend from the module in root into out, with env added.
func goBuild(ctx context.Context, root, out string, env ...string) error {
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-o", out,
		"./cmd/stend")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), env...)
	if data, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build %s: %w\n%s", out, err, data)
	}
	return nil
}

// Docker runs docker with args in the directory of the commands and
// returns its output, stdout and stderr.
func Docker(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = build.Dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// Random returns 8 random hex digits.
func Random() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Project is a project whose stands run on this machine: a copy of the
// fixture that NewProject made, or another one once Setup has run.
type Project struct {
	Dir  string // of the project
	Name string // the project name, orders-api-<random> for a copy
	Home string // STEND_HOME of its commands
}

// NewProject copies the fixture into a new directory. .stend/local.yaml
// gives it a name of its own and the image of the sidecar.
func NewProject(t *testing.T) *Project {
	t.Helper()
	b := Setup(t)
	tmp := t.TempDir()
	p := &Project{Dir: filepath.Join(tmp, "orders-api"),
		Name: "orders-api-" + Random(), Home: filepath.Join(tmp, "home")}
	CopyFixture(t, p.Dir)
	WriteFile(t, filepath.Join(p.Dir, ".stend", "local.yaml"),
		"# This checkout: a project name of its own, and the image of\n"+
			"# stend built from the checkout under test.\n"+
			"project: "+p.Name+"\n"+
			"stend:\n  image: "+b.Image+"\n")
	return p
}

// CopyFixture copies the fixture into dir, which must not exist.
func CopyFixture(t *testing.T, dir string) {
	t.Helper()
	b := Setup(t)
	if err := os.CopyFS(dir, os.DirFS(b.fixture)); err != nil {
		t.Fatal(err)
	}
}

// WriteFile writes a file and the directories above it.
func WriteFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// ID returns the compose project of the stand name: stend-<project>, or
// stend-<project>_<name> for a copy.
func (p *Project) ID(name string) string {
	if name == "" {
		return "stend-" + p.Name
	}
	return "stend-" + p.Name + "_" + name
}

// Result is what a command of stend did.
type Result struct {
	Stdout, Stderr string
	Err            error
}

// String shows the result for a failure message.
func (r Result) String() string {
	return fmt.Sprintf("%v\nstdout:\n%s\nstderr:\n%s", r.Err, r.Stdout,
		r.Stderr)
}

// Command returns the command of stend with args in the project
// directory (-C).
func (p *Project) Command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, build.Bin,
		append([]string{"-C", p.Dir}, args...)...)
	cmd.Dir = build.Dir
	cmd.Env = Environ(p.Home)
	return cmd
}

// Run runs stend with args in the project directory. The log of the test
// gets what it shows on stdout; stderr, with the output of the builds and
// of compose, only goes into a failure message.
func (p *Project) Run(t *testing.T, args ...string) Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	cmd := p.Command(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	t.Logf("stend %s: %v\n%s", strings.Join(args, " "), err, stdout.String())
	return Result{Stdout: stdout.String(), Stderr: stderr.String(), Err: err}
}

// Must runs stend with args in the project directory and fails the test
// when it fails.
func (p *Project) Must(t *testing.T, args ...string) Result {
	t.Helper()
	r := p.Run(t, args...)
	if r.Err != nil {
		t.Fatalf("stend %s: %s", strings.Join(args, " "), r)
	}
	return r
}

// Environ returns the environment of stend: that of the test without the
// variables of stend and compose a shell may have set, with home as
// STEND_HOME.
func Environ(home string) []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "STEND_") ||
			strings.HasPrefix(kv, "COMPOSE_")
	})
	return append(env, "STEND_HOME="+home)
}

// Up starts the stand name ("" is the default stand) with args added to
// stend up. The stand is removed when the test ends, also when it fails.
func (p *Project) Up(t *testing.T, name string, args ...string) Result {
	t.Helper()
	id := p.ID(name)
	t.Cleanup(func() { Remove(t, id) })
	if name != "" {
		args = append(args, "--name", name)
	}
	r := p.Must(t, append([]string{"up"}, args...)...)
	if !strings.Contains(r.Stdout, id+" is up") {
		t.Errorf("stend up: want %q in the output:\n%s", id+" is up",
			r.Stdout)
	}
	return r
}

// Remove removes the compose project id with its containers, networks and
// volumes and the images compose built for it, whatever state a failed
// test left it in: by its name, without compose files, as stend prune
// does.
func Remove(t *testing.T, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	out, err := Docker(ctx, "compose", "--project-name", id, "down",
		"--volumes", "--remove-orphans")
	if err != nil {
		t.Errorf("remove the stand %s: %v\n%s", id, err, out)
	}
	out, err = Docker(ctx, "image", "ls", "--filter",
		"label="+ProjectLabel+"="+id, "--format", "{{.Repository}}:{{.Tag}}")
	if err != nil {
		t.Errorf("images of the stand %s: %v\n%s", id, err, out)
		return
	}
	if images := strings.Fields(out); len(images) > 0 {
		out, err := Docker(ctx, append([]string{"image", "rm"}, images...)...)
		if err != nil {
			t.Errorf("remove the images of the stand %s: %v\n%s", id, err,
				out)
		}
	}
}

// CheckGone checks that no container, network or volume of the compose
// project id is left.
func CheckGone(t *testing.T, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	filter := "label=" + ProjectLabel + "=" + id
	for _, args := range [][]string{
		{"container", "ls", "--all", "--quiet", "--filter", filter},
		{"network", "ls", "--quiet", "--filter", filter},
		{"volume", "ls", "--quiet", "--filter", filter},
	} {
		out, err := Docker(ctx, args...)
		if err != nil {
			t.Errorf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
			continue
		}
		if left := strings.Fields(out); len(left) > 0 {
			t.Errorf("the stand %s left %d %s(s): %v", id, len(left),
				args[0], left)
		}
	}
}
