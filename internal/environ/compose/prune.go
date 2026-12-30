package compose

import (
	"context"
	"fmt"
	"io"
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
// without such a container are not looked at. It refuses a Docker daemon not
// reached through a socket of this machine: the directories of its stands may
// be on another machine, and every one of them would look gone.
func (p *Pruner) Stands(ctx context.Context) ([]Stand, error) {
	docker := &Command{Environ: p.Environ, Runner: p.Runner}
	host, err := docker.docker(ctx, "docker context inspect", "context",
		"inspect", "--format", "{{.Endpoints.docker.Host}}")
	if err != nil {
		return nil, err
	}
	host = strings.TrimSpace(host)
	if !strings.HasPrefix(host, "unix://") && !strings.HasPrefix(host, "npipe://") {
		return nil, fmt.Errorf("find the stands whose directory is gone: docker "+
			"runs at %s, and the directories may be on another machine: run "+
			"stend prune there", host)
	}
	ids, err := docker.dockerPS(ctx, environ.ManagedLabel+"=true",
		labelField(projectLabel))
	if err != nil {
		return nil, err
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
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
	owners, err := byName(id, p.Environ, p.Runner).owners(ctx)
	if err != nil {
		return Stand{}, err
	}
	s := Stand{ID: id, Containers: len(owners)}
	for _, o := range owners {
		if !o.managed {
			s.Unmanaged++
		}
		if !slices.Contains(s.Dirs, o.dir) {
			s.Dirs = append(s.Dirs, o.dir)
		}
	}
	slices.Sort(s.Dirs)
	there := func(dir string) bool { return !gone(dir) }
	s.Gone = len(s.Dirs) > 0 && !slices.ContainsFunc(s.Dirs, there)
	return s, nil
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
		return fmt.Errorf("the stand %s has %d of %d containers without the label %s: left alone",
			id, s.Unmanaged, s.Containers, environ.ManagedLabel)
	case !s.Gone:
		return fmt.Errorf("the stand %s was started in %q, which is not "+
			"gone: left alone", id, s.Dirs)
	}
	return byName(id, p.Environ, p.Runner).Run(ctx, progressStdio(p.Progress),
		"down", "--volumes", "--remove-orphans")
}
