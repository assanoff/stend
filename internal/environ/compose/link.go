package compose

// The networks of needed stands (needs of the manifest). A stand and the
// stands it needs share a network of their own beside those of their
// compose files: the services of a needed stand are there only as
// <service>.<name>, those of the stand that needs them under no name.
// Compose cannot join a service to a network without its bare name, and
// Docker resolves a name on every network of a container: with app, postgres
// or toxiproxy of two stands on one network, a service would reach the one
// of the other stand. So stend connects the containers by docker network
// connect.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/assanoff/stend/internal/environ"
)

// link is a network of needed stands that a stand is on.
type link struct {
	network string
	// as names the stand there: its services are <service>.<as>. Empty for
	// the stand that needs the others.
	as string
}

// links returns the networks of needed stands that env is on: the one with
// those it needs, and the one of the stand it was started for.
func links(env *environ.Env) []link {
	var ls []link
	if len(env.Manifest.Needs) > 0 {
		ls = append(ls, link{network: environ.NeedsNetwork(env.ID())})
	}
	if n := env.NeededBy; n != nil {
		ls = append(ls, link{network: environ.NeedsNetwork(n.Stand),
			as: n.As})
	}
	return ls
}

// link creates the containers of the stand env that compose up with args
// would start, without starting them, and connects them to the networks of
// links: a service reaches the stands it needs from its first moment. It
// does nothing for a stand without links.
func (d *Driver) link(ctx context.Context, c *Command, env *environ.Env,
	args ...string) error {
	ls := links(env)
	if len(ls) == 0 {
		return nil
	}
	err := c.Run(ctx, d.progress(), append([]string{"up", "--no-start"},
		args...)...)
	if err != nil {
		return err
	}
	containers, err := c.inspect(ctx)
	if err != nil {
		return err
	}
	for _, l := range ls {
		if err := c.ensureNetwork(ctx, l.network); err != nil {
			return err
		}
		for _, ct := range containers {
			if err := c.connect(ctx, ct, l); err != nil {
				return err
			}
		}
	}
	return nil
}

// inspected is a container as docker inspect shows it.
type inspected struct {
	ID     string `json:"Id"`
	Config struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	NetworkSettings struct {
		Networks map[string]struct {
			Aliases []string `json:"Aliases"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

// inspect returns the containers of the compose project of c.
func (c *Command) inspect(ctx context.Context) ([]inspected, error) {
	ids, err := c.list(ctx, "ps", "--all", "--quiet", "--filter",
		"label="+projectLabel+"="+c.Project)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	var out bytes.Buffer
	err = c.run(ctx, "docker inspect", append([]string{"inspect", "--type",
		"container"}, ids...), environ.Stdio{Stdout: &out})
	if err != nil {
		return nil, err
	}
	var containers []inspected
	if err := json.Unmarshal(out.Bytes(), &containers); err != nil {
		return nil, fmt.Errorf("docker inspect: %w", err)
	}
	return containers, nil
}

// connect connects the container ct to the network of l, unless it is there
// under its name already. A container without a network of its own, as with
// network_mode host, cannot join one and is left out.
func (c *Command) connect(ctx context.Context, ct inspected, l link) error {
	networks := ct.NetworkSettings.Networks
	_, host := networks["host"]
	_, none := networks["none"]
	if len(networks) == 0 || host || none {
		return nil
	}
	args := []string{"network", "connect"}
	alias := ""
	if l.as != "" {
		alias = ct.Config.Labels[serviceLabel] + "." + l.as
		args = append(args, "--alias", alias)
	}
	if n, ok := networks[l.network]; ok {
		if alias == "" || slices.Contains(n.Aliases, alias) {
			return nil
		}
		// the need has another name since
		_, err := c.list(ctx, "network", "disconnect", l.network, ct.ID)
		if err != nil {
			return err
		}
	}
	_, err := c.list(ctx, append(args, l.network, ct.ID)...)
	return err
}

// ensureNetwork creates the network name unless it is there.
func (c *Command) ensureNetwork(ctx context.Context, name string) error {
	ok, err := c.hasNetwork(ctx, name)
	if ok || err != nil {
		return err
	}
	_, err = c.list(ctx, "network", "create", "--label",
		environ.ManagedLabel+"=true", name)
	return err
}

// removeUnused removes the network name when no container, running or not,
// is on it.
func (c *Command) removeUnused(ctx context.Context, name string) error {
	ok, err := c.hasNetwork(ctx, name)
	if !ok || err != nil {
		return err
	}
	ids, err := c.list(ctx, "ps", "--all", "--quiet", "--filter",
		"network="+name)
	if err != nil || len(ids) > 0 {
		return err
	}
	_, err = c.list(ctx, "network", "rm", name)
	return err
}

// hasNetwork tells whether stend created the network name on this machine.
func (c *Command) hasNetwork(ctx context.Context, name string) (bool, error) {
	names, err := c.list(ctx, "network", "ls", "--filter",
		"label="+environ.ManagedLabel+"=true", "--format", "{{.Name}}")
	return slices.Contains(names, name), err
}

// list runs docker args, a command of docker itself, and returns the words
// of its output.
func (c *Command) list(ctx context.Context, args ...string) ([]string,
	error) {
	var out bytes.Buffer
	err := c.run(ctx, "docker "+strings.Join(args[:min(2, len(args))], " "),
		args, environ.Stdio{Stdout: &out})
	return strings.Fields(out.String()), err
}
