package environ

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
	"unicode"
)

// CoverFlagsVar is the variable that gives build.run the flags of go build
// for coverage: -cover and, with coverage.packages, -coverpkg; empty
// without coverage. stend sets it for the build. A command takes it
// unquoted, so that the flags are words of their own:
//
//	go build ${STEND_COVER_FLAGS} -o bin/orders-api ./cmd/orders-api
const CoverFlagsVar = "STEND_COVER_FLAGS"

// waitDelay bounds the wait for the output of a canceled build command: a
// process it started may keep the output open.
const waitDelay = time.Second

// Builder runs the build of a stand on this machine: the commands of
// build.run, before compose builds the images from what they wrote.
type Builder struct {
	// Arch returns the architecture of the Docker server as Go names it
	// (amd64, arm64): the default of GOARCH, since the binaries run there.
	// It is called only for a build with commands and without GOARCH. Nil
	// leaves GOARCH to go, which builds for this machine.
	Arch func(ctx context.Context) (string, error)
	// Progress receives the output of the commands as they run; nil drops
	// it, and the error of a failing command carries its stderr.
	Progress io.Writer
}

// Build runs the commands of build.run of env one after another, each by
// sh -e -c in the source directory env.Source, and stops at the first one
// that fails. Without build.run it does nothing: compose builds the images
// from their Dockerfiles.
//
// The commands get these variables, a later one over an earlier one: those
// of the env files, the environment of stend (env.Environ), build.env, then
// SourceVar, unless build.env sets it, and CoverFlagsVar. So ${VAR} in
// build.run sees what the manifest sees. GOARCH that none of them sets, or
// sets empty, is the architecture of the Docker server.
func (b *Builder) Build(ctx context.Context, env *Env) error {
	m := env.Manifest
	if len(m.Build.Run) == 0 {
		return nil
	}
	if err := checkSource(env.Source); err != nil {
		return err
	}
	vars, err := b.buildEnv(ctx, env)
	if err != nil {
		return err
	}
	for i, line := range m.Build.Run {
		err := b.run(ctx, env.Source, vars, line)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return m.Problem(fmt.Sprintf("build.run[%d]", i), "%s: %v",
				Shown(line), err)
		}
	}
	return nil
}

// checkSource checks that dir, the source directory, is there to run the
// build in.
func checkSource(dir string) error {
	if dir == "" {
		return errors.New("build.run: the source directory is not set")
	}
	fi, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("build.run: the source directory %s does not exist",
			dir)
	case err != nil:
		return fmt.Errorf("build.run: %w", err)
	case !fi.IsDir():
		return fmt.Errorf("build.run: the source %s is not a directory", dir)
	}
	return nil
}

// buildEnv returns the environment of the build commands of env, as Build
// describes it.
func (b *Builder) buildEnv(ctx context.Context, env *Env) ([]string,
	error) {
	m := env.Manifest
	vars := map[string]string{}
	if env.Vars != nil {
		maps.Copy(vars, env.Vars.FileVars())
	}
	base := env.Environ
	if base == nil {
		base = os.Environ()
	}
	for _, kv := range base {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			vars[k] = v
		}
	}
	maps.Copy(vars, m.Build.Env)
	if _, ok := m.Build.Env[SourceVar]; !ok {
		vars[SourceVar] = env.Source
	}
	vars[CoverFlagsVar] = coverFlags(env)
	if vars["GOARCH"] == "" && b.Arch != nil {
		arch, err := b.Arch(ctx)
		if err != nil {
			return nil, fmt.Errorf("build.run: GOARCH: cannot learn the "+
				"architecture of the Docker server (set GOARCH in build.env "+
				"to go without it): %w", err)
		}
		vars["GOARCH"] = arch
	}
	list := make([]string, 0, len(vars))
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		list = append(list, k+"="+vars[k])
	}
	return list, nil
}

// coverFlags returns the value of CoverFlagsVar for env: -cover with
// coverage, and -coverpkg with the packages of coverage.packages, which may
// be separated by commas or spaces; empty without coverage.
func coverFlags(env *Env) string {
	if !env.Cover {
		return ""
	}
	flags := "-cover"
	if c := env.Manifest.Coverage; c != nil {
		pkgs := strings.FieldsFunc(c.Packages, isListSeparator)
		if len(pkgs) > 0 {
			flags += " -coverpkg=" + strings.Join(pkgs, ",")
		}
	}
	return flags
}

// isListSeparator reports whether r separates the items of a list of
// packages.
func isListSeparator(r rune) bool {
	return r == ',' || unicode.IsSpace(r)
}

// run runs one command of build.run by sh in dir with the environment
// vars, NAME=value.
func (b *Builder) run(ctx context.Context, dir string, vars []string,
	line string) error {
	cmd := exec.CommandContext(ctx, "sh", "-e", "-c", line)
	cmd.Dir, cmd.Env, cmd.WaitDelay = dir, vars, waitDelay
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = b.Progress, b.Progress
	if b.Progress == nil {
		cmd.Stderr = &stderr
	}
	err := cmd.Run()
	if msg := strings.TrimSpace(stderr.String()); err != nil && msg != "" {
		return errors.New(msg)
	}
	return err
}

// Shown returns a command of the manifest, of build.run or of
// reset.remigrate, as messages show it: its first line, followed by ...
// when more lines follow.
func Shown(line string) string {
	first, rest, _ := strings.Cut(strings.TrimSpace(line), "\n")
	if strings.TrimSpace(rest) != "" {
		return first + " ..."
	}
	return first
}
