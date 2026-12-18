package environ

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/manifest"
)

// buildStand writes the files of a project into a new directory, with an
// empty src/ for its sources, and returns its default stand: the manifest
// loaded and expanded from the process environment procEnv, which the
// stand's commands get too.
func buildStand(t *testing.T, files map[string]string, procEnv []string) *Env {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Load(manifest.Paths{Root: root})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	vars, err := m.Expand(func(name string) (string, bool) {
		for _, kv := range procEnv {
			if k, v, _ := strings.Cut(kv, "="); k == name {
				return v, true
			}
		}
		return "", false
	})
	if err != nil {
		t.Fatalf("Expand: %v", err)
	}
	return &Env{Manifest: m, Vars: vars, Source: src, Environ: procEnv}
}

// buildManifest is a manifest with the given build section.
func buildManifest(build string) string {
	return "project: orders-api\napp: { service: app, port: 8080 }\n" + build
}

// arch is a Builder.Arch that counts its calls.
type arch struct {
	name  string
	err   error
	calls int
}

func (a *arch) get(context.Context) (string, error) {
	a.calls++
	return a.name, a.err
}

// readEnv reads the output of env into a map.
func readEnv(t *testing.T, path string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{}
	for line := range strings.Lines(string(data)) {
		k, v, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		vars[k] = v
	}
	return vars
}

func TestBuild(t *testing.T) {
	env := buildStand(t, map[string]string{
		".stend/stend.yaml": buildManifest(`env_files: [.env]
build:
  run:
    - pwd > pwd.txt
    - env > env.txt
    - echo "$FROM_FILE/${FROM_SHELL}/${STEND_COVER_FLAGS}/$GOARCH" > vars.txt
  env:
    CGO_ENABLED: "0"
    IN_ALL: build
    OUT: ${OUT_DIR:-bin}
`),
		".env": "FROM_FILE=file\nIN_FILE_AND_SHELL=file\nIN_ALL=file\n",
	}, []string{
		"PATH=" + os.Getenv("PATH"),
		"FROM_SHELL=shell",
		"IN_FILE_AND_SHELL=shell",
		"IN_ALL=shell",
		"STEND_COVER_FLAGS=from the shell",
		"STEND_SOURCE=/elsewhere",
	})
	a := &arch{name: "arm64"}
	if err := (&Builder{Arch: a.get}).Build(context.Background(), env); err != nil {
		t.Fatalf("Build: %v", err)
	}

	pwd, err := os.ReadFile(filepath.Join(env.Source, "pwd.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(env.Source)
	got, _ := filepath.EvalSymlinks(strings.TrimSpace(string(pwd)))
	if got != want {
		t.Errorf("the commands ran in %s, want the source %s", got, want)
	}

	vars := readEnv(t, filepath.Join(env.Source, "env.txt"))
	for k, want := range map[string]string{
		"FROM_FILE":         "file",
		"FROM_SHELL":        "shell",
		"IN_FILE_AND_SHELL": "shell", // the environment over the env files
		"IN_ALL":            "build", // build.env over the environment
		"CGO_ENABLED":       "0",
		"OUT":               "bin",
		"STEND_SOURCE":      env.Source,
		"STEND_COVER_FLAGS": "",
		"GOARCH":            "arm64",
	} {
		if got, ok := vars[k]; !ok || got != want {
			t.Errorf("%s = %q (set %v), want %q", k, got, ok, want)
		}
	}
	if a.calls != 1 {
		t.Errorf("Arch called %d times, want once", a.calls)
	}

	out, err := os.ReadFile(filepath.Join(env.Source, "vars.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != "file/shell//arm64" {
		t.Errorf("${VAR} in build.run: %q, want file/shell//arm64", got)
	}
}

func TestBuild_Environ(t *testing.T) {
	tests := []struct {
		name    string
		file    string // of the env file
		build   string // build.env
		procEnv []string
		arch    *arch
		want    map[string]string // "" for a variable that is not set
		calls   int
	}{
		{
			name:  "GOARCH from the Docker server",
			arch:  &arch{name: "arm64"},
			want:  map[string]string{"GOARCH": "arm64"},
			calls: 1,
		},
		{
			name:    "GOARCH set empty",
			procEnv: []string{"GOARCH="},
			arch:    &arch{name: "arm64"},
			want:    map[string]string{"GOARCH": "arm64"},
			calls:   1,
		},
		{
			name:    "GOARCH of the environment",
			procEnv: []string{"GOARCH=386"},
			arch:    &arch{name: "arm64"},
			want:    map[string]string{"GOARCH": "386"},
		},
		{
			name: "GOARCH of an env file",
			file: "GOARCH=riscv64\n",
			arch: &arch{name: "arm64"},
			want: map[string]string{"GOARCH": "riscv64"},
		},
		{
			name:    "GOARCH of build.env",
			build:   "GOARCH: amd64",
			procEnv: []string{"GOARCH=386"},
			arch:    &arch{err: errors.New("no daemon")},
			want:    map[string]string{"GOARCH": "amd64"},
		},
		{
			name: "no Arch",
			want: map[string]string{"GOARCH": ""},
		},
		{
			name:    "a source of build.env",
			build:   "STEND_SOURCE: /monorepo",
			procEnv: []string{"STEND_SOURCE=/elsewhere"},
			want:    map[string]string{"STEND_SOURCE": "/monorepo"},
		},
		{
			name:    "cover flags of stend",
			build:   "STEND_COVER_FLAGS: -race",
			procEnv: []string{"STEND_COVER_FLAGS=-x"},
			want:    map[string]string{"STEND_COVER_FLAGS": ""},
		},
		{
			name:    "a line without =",
			procEnv: []string{"BROKEN", "=x", "OK=1"},
			want:    map[string]string{"BROKEN": "", "OK": "1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{
				".stend/stend.yaml": buildManifest("env_files: [.env]\n" +
					"build:\n  run: [go build]\n  env: {" + tt.build + "}\n"),
				".env": tt.file,
			}
			// not nil: nil would be the environment of this process
			env := buildStand(t, files, append([]string{}, tt.procEnv...))
			b := &Builder{}
			if tt.arch != nil {
				b.Arch = tt.arch.get
			}
			list, err := b.buildEnv(context.Background(), env)
			if err != nil {
				t.Fatalf("environ: %v", err)
			}
			got := map[string]string{}
			for _, kv := range list {
				k, v, _ := strings.Cut(kv, "=")
				got[k] = v
			}
			for k, want := range tt.want {
				if got[k] != want {
					t.Errorf("%s = %q, want %q", k, got[k], want)
				}
			}
			if _, ok := got["STEND_COVER_FLAGS"]; !ok {
				t.Error("STEND_COVER_FLAGS is not set")
			}
			if tt.arch != nil && tt.arch.calls != tt.calls {
				t.Errorf("Arch called %d times, want %d", tt.arch.calls, tt.calls)
			}
		})
	}
}

func TestBuild_ProcessEnvironment(t *testing.T) {
	t.Setenv("STEND_TEST_BUILD", "from the process")
	env := buildStand(t, map[string]string{
		".stend/stend.yaml": buildManifest("build: { run: [go build] }\n"),
	}, nil)
	env.Vars = nil
	list, err := (&Builder{}).buildEnv(context.Background(), env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(list, "\n"),
		"\nSTEND_TEST_BUILD=from the process\n") {
		t.Errorf("nil Environ: the environment of the process is missing")
	}
}

func TestCoverFlags(t *testing.T) {
	tests := []struct {
		name     string
		cover    bool
		coverage *manifest.Coverage
		want     string
	}{
		{"no coverage", false, nil, ""},
		{"--no-cover", false, &manifest.Coverage{Packages: "./..."}, ""},
		{"without a coverage section", true, nil, "-cover"},
		{"without packages", true, &manifest.Coverage{Dir: "/covdata"}, "-cover"},
		{"packages", true, &manifest.Coverage{Packages: "./..."},
			"-cover -coverpkg=./..."},
		{"a list", true, &manifest.Coverage{Packages: "./internal/..., ./cmd/..."},
			"-cover -coverpkg=./internal/...,./cmd/..."},
		{"spaces", true, &manifest.Coverage{Packages: " ./internal/...  ./cmd/... "},
			"-cover -coverpkg=./internal/...,./cmd/..."},
	}
	for _, tt := range tests {
		env := &Env{
			Manifest: &manifest.Manifest{Coverage: tt.coverage},
			Cover:    tt.cover,
		}
		if got := coverFlags(env); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

// TestBuild_GoCover builds a program with go build ${STEND_COVER_FLAGS}:
// with coverage the binary writes its counters to GOCOVERDIR, without it
// the empty variable adds no argument.
func TestBuild_GoCover(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go on PATH")
	}
	for _, cover := range []bool{true, false} {
		t.Run(fmt.Sprintf("cover=%v", cover), func(t *testing.T) {
			env := buildStand(t, map[string]string{
				".stend/stend.yaml": buildManifest(`build:
  run:
    - go build -trimpath ${STEND_COVER_FLAGS} -o bin/orders-api .
  env: { CGO_ENABLED: "0" }
coverage: { packages: ./... }
`),
				"src/go.mod":  "module example.com/orders\n\ngo 1.22\n",
				"src/main.go": "package main\n\nfunc main() { println(\"orders\") }\n",
			}, os.Environ())
			env.Cover = cover
			b := &Builder{Arch: (&arch{name: runtime.GOARCH}).get}
			if err := b.Build(context.Background(), env); err != nil {
				t.Fatalf("Build: %v", err)
			}

			covdata := t.TempDir()
			run := exec.Command(filepath.Join(env.Source, "bin", "orders-api"))
			run.Env = append(os.Environ(), "GOCOVERDIR="+covdata)
			if out, err := run.CombinedOutput(); err != nil {
				t.Fatalf("the binary: %v\n%s", err, out)
			}
			meta, _ := filepath.Glob(filepath.Join(covdata, "covmeta.*"))
			if cover != (len(meta) > 0) {
				t.Errorf("coverage counters written: %v, want %v", len(meta) > 0,
					cover)
			}
		})
	}
}

func TestBuild_Failure(t *testing.T) {
	env := buildStand(t, map[string]string{
		".stend/stend.yaml": buildManifest(`build:
  run:
    - "true"
    - echo oops >&2; exit 3
    - touch never
`),
	}, []string{"PATH=" + os.Getenv("PATH")})
	at := fmt.Sprintf(".stend/stend.yaml:%d: build.run[1]: echo oops >&2; exit 3: ",
		env.Manifest.Origin("build.run").Line)

	err := (&Builder{}).Build(context.Background(), env)
	if err == nil || err.Error() != at+"oops" {
		t.Errorf("err = %v\nwant %soops", err, at)
	}

	var progress bytes.Buffer
	err = (&Builder{Progress: &progress}).Build(context.Background(), env)
	if err == nil || err.Error() != at+"exit status 3" {
		t.Errorf("err with progress = %v\nwant %sexit status 3", err, at)
	}
	if progress.String() != "oops\n" {
		t.Errorf("progress = %q, want the output of the command", progress.String())
	}
	if _, err := os.Stat(filepath.Join(env.Source, "never")); err == nil {
		t.Error("the command after the failing one ran")
	}
}

// TestBuild_MultiLine runs a command of several lines: the first line that
// fails stops it.
func TestBuild_MultiLine(t *testing.T) {
	env := buildStand(t, map[string]string{
		".stend/stend.yaml": buildManifest("build:\n  run:\n    - |\n" +
			"      echo built > first\n      false\n      touch after\n"),
	}, []string{"PATH=" + os.Getenv("PATH")})
	err := (&Builder{}).Build(context.Background(), env)
	if err == nil || !strings.HasSuffix(err.Error(),
		"build.run[0]: echo built > first ...: exit status 1") {
		t.Errorf("err = %v, want the first line of the command and its exit status", err)
	}
	if _, err := os.Stat(filepath.Join(env.Source, "first")); err != nil {
		t.Errorf("the first line did not run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.Source, "after")); err == nil {
		t.Error("the line after the failing one ran")
	}
}

func TestBuild_Source(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "ran")
	tests := []struct {
		name, source, want string
	}{
		{"missing", filepath.Join(dir, "orders-api"),
			"build.run: the source directory " + filepath.Join(dir, "orders-api") +
				" does not exist"},
		{"a file", file, "build.run: the source " + file + " is not a directory"},
		{"not set", "", "build.run: the source directory is not set"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := buildStand(t, map[string]string{
				".stend/stend.yaml": buildManifest(
					"build: { run: [\"touch " + marker + "\"] }\n"),
			}, []string{"PATH=" + os.Getenv("PATH")})
			env.Source = tt.source
			a := &arch{name: "amd64"}
			err := (&Builder{Arch: a.get}).Build(context.Background(), env)
			if err == nil || err.Error() != tt.want {
				t.Errorf("err = %v\nwant %s", err, tt.want)
			}
			if _, err := os.Stat(marker); err == nil {
				t.Error("the command ran")
			}
			if a.calls != 0 {
				t.Error("Arch called before the source was checked")
			}
		})
	}
}

func TestBuild_NoCommands(t *testing.T) {
	env := buildStand(t, map[string]string{
		".stend/stend.yaml": buildManifest("build: { env: { GOOS: linux } }\n"),
	}, nil)
	env.Source = ""
	a := &arch{err: errors.New("no daemon")}
	if err := (&Builder{Arch: a.get}).Build(context.Background(), env); err != nil {
		t.Errorf("Build without build.run: %v", err)
	}
	if a.calls != 0 {
		t.Error("Arch called for a build without commands")
	}
}

func TestBuild_ArchFailure(t *testing.T) {
	env := buildStand(t, map[string]string{
		".stend/stend.yaml": buildManifest("build: { run: [touch ran] }\n"),
	}, []string{"PATH=" + os.Getenv("PATH")})
	cause := errors.New("docker version: Cannot connect to the Docker daemon")
	err := (&Builder{Arch: (&arch{err: cause}).get}).Build(context.Background(), env)
	want := "build.run: GOARCH: cannot learn the architecture of the Docker " +
		"server (set GOARCH in build.env to go without it): " + cause.Error()
	if !errors.Is(err, cause) || err.Error() != want {
		t.Errorf("err = %v\nwant %s", err, want)
	}
	if _, err := os.Stat(filepath.Join(env.Source, "ran")); err == nil {
		t.Error("the command ran")
	}
}

func TestBuild_Canceled(t *testing.T) {
	env := buildStand(t, map[string]string{
		".stend/stend.yaml": buildManifest("build: { run: [sleep 10, touch ran] }\n"),
	}, []string{"PATH=" + os.Getenv("PATH")})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := (&Builder{}).Build(ctx, env); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled before: err = %v, want context.Canceled", err)
	}

	ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := (&Builder{}).Build(ctx, env)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("canceled while running: err = %v, want the deadline", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Build returned after %v", d)
	}
	if _, err := os.Stat(filepath.Join(env.Source, "ran")); err == nil {
		t.Error("the command after the canceled one ran")
	}
}

func TestShown(t *testing.T) {
	tests := map[string]string{
		"go build ./...":                  "go build ./...",
		"  go generate ./...\n":           "go generate ./...",
		"go generate ./...\ngo build .\n": "go generate ./... ...",
		"  migrate down\nup\n":            "migrate down ...",
		"set -x\n  migrate reset ":        "set -x ...",
	}
	for line, want := range tests {
		if got := Shown(line); got != want {
			t.Errorf("Shown(%q) = %q, want %q", line, got, want)
		}
	}
}
