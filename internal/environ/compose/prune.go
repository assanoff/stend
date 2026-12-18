package compose

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/assanoff/stend/internal/environ"
)

// Stand is a stand of this machine as its containers show it: a compose
// project with a container that carries environ.ManagedLabel.
type Stand struct {
	// ID is the compose project, the ID of the stand.
	ID string
	// Dirs are the project directories its containers were started in,
	// sorted.
	Dirs []string
	// Containers is the number of its containers, running or not.
	Containers int
	// Unmanaged is the number of its containers without the label: another
	// tool started containers in the same compose project.
	Unmanaged int
	// Gone means that every directory of Dirs is gone, so no checkout can
	// remove the stand any more.
	Gone bool
}

// Prunable tells whether Pruner.Remove removes the stand: its directories
// are gone and all its containers are stend's.
func (s Stand) Prunable() bool {
	return s.Gone && s.Unmanaged == 0
}

// Pruner finds the stands of this machine by the label of their containers
// and removes those whose project directory is gone. It needs no compose
// files: they are gone with the directory.
type Pruner struct {
	// Runner runs docker; nil is Exec.
	Runner Runner
	// Environ is the environment of docker; nil is the environment of this
	// process.
	Environ []string
	// Progress receives the output of the removal; nil drops it, and its
	// errors carry compose's stderr.
	Progress io.Writer
}

// Stands returns the stands of this machine, sorted by ID: the compose
// projects with a container that carries environ.ManagedLabel. Projects
// without such a container are not looked at.
func (p *Pruner) Stands(ctx context.Context) ([]Stand, error) {
	out, err := p.ps(ctx, environ.ManagedLabel+"=true",
		`{{.Label "`+projectLabel+`"}}`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for line := range strings.Lines(out) {
		id := strings.TrimSpace(line)
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	stands := make([]Stand, 0, len(ids))
	for _, id := range ids {
		s, err := p.stand(ctx, id)
		if err != nil {
			return nil, err
		}
		if s.Containers > 0 {
			stands = append(stands, s)
		}
	}
	return stands, nil
}

// stand returns the stand id with all the containers of its compose
// project, with the label or without it.
func (p *Pruner) stand(ctx context.Context, id string) (Stand, error) {
	out, err := p.ps(ctx, projectLabel+"="+id,
		`{{.Label "`+environ.ManagedLabel+`"}}`+"\t"+
			`{{.Label "`+workingDirLabel+`"}}`)
	if err != nil {
		return Stand{}, err
	}
	s := Stand{ID: id}
	for line := range strings.Lines(out) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}
		managed, dir, _ := strings.Cut(line, "\t")
		s.Containers++
		if managed != "true" {
			s.Unmanaged++
		}
		if !slices.Contains(s.Dirs, dir) {
			s.Dirs = append(s.Dirs, dir)
		}
	}
	slices.Sort(s.Dirs)
	s.Gone = len(s.Dirs) > 0
	for _, dir := range s.Dirs {
		if !gone(dir) {
			s.Gone = false
		}
	}
	return s, nil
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

// ps runs docker ps over all containers that match the label filter and
// returns its output in format, a line a container.
func (p *Pruner) ps(ctx context.Context, filter, format string) (string,
	error) {
	c := &Command{Environ: p.Environ, Runner: p.Runner}
	var out bytes.Buffer
	err := c.run(ctx, "docker ps", []string{"ps", "--all",
		"--filter", "label=" + filter, "--format", format},
		environ.Stdio{Stdout: &out})
	return out.String(), err
}

// Remove removes the stand id with its containers, networks and volumes, by
// `docker compose --project-name <id> down` without compose files: compose
// finds them by the label of the project. It looks at the stand again first
// and refuses one that is not Prunable: a project with a container that is
// not stend's, or whose directory is there. A stand without containers is
// left as it is.
func (p *Pruner) Remove(ctx context.Context, id string) error {
	s, err := p.stand(ctx, id)
	switch {
	case err != nil:
		return err
	case s.Containers == 0:
		return nil
	case s.Unmanaged > 0:
		return fmt.Errorf("the stand %s has %d of %d containers without "+
			"the label %s: left alone", id, s.Unmanaged, s.Containers,
			environ.ManagedLabel)
	case !s.Gone:
		return fmt.Errorf("the stand %s was started in %q, which is not "+
			"gone: left alone", id, s.Dirs)
	}
	// The project name alone: with it and without --file compose reads no
	// compose file, not even one of the working directory, and Command.Env
	// drops COMPOSE_FILE.
	c := &Command{Project: id, Environ: p.Environ, Runner: p.Runner}
	var stdio environ.Stdio
	if p.Progress != nil {
		stdio = environ.Stdio{Stdout: p.Progress, Stderr: p.Progress}
	}
	return c.run(ctx, "docker compose down", []string{"compose",
		"--project-name", id, "down", "--volumes", "--remove-orphans"},
		stdio)
}
