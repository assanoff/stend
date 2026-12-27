package compose

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/manifest"
)

// Where the sidecar's image looks for the reports.
const (
	// hostReportTarget holds the report of the runs started outside the UI.
	hostReportTarget = "/opt/stend/host-report"
	// coverReportTarget holds the coverage report, next to the report of
	// the runs started in the UI.
	coverReportTarget = "/opt/stend/report/coverage"
)

// override returns the override file of the stand env: a compose file given
// after the compose files of the project, whose config is cfg. It lets
// copies of a stand run side by side on one machine without editing the
// compose files:
//
//   - every published port moves to a port Docker chooses on 127.0.0.1,
//     unless env.FixedPorts;
//   - container, network and volume names that do not start with the
//     compose project name (see fixed) are dropped, so compose names them
//     by the project; external networks and volumes are kept. A dropped
//     container name stays an alias of its service on the networks of the
//     stand;
//   - an image the stand builds gets a tag of the stand (see standImages);
//   - every service gets environ.ManagedLabel;
//   - the sidecar, when the compose files describe it, mounts the report
//     directory of the stand and, with env.Cover, its coverage report;
//   - with env.Cover the application writes its coverage counters to
//     env.CoverDir().
//
// The mounts are bind mounts of the long syntax: compose does not create
// their directories, the driver does before it starts the stand.
func override(env *environ.Env, cfg *Config) ([]byte, error) {
	m := env.Manifest
	if err := hasService(m, cfg, "app.service", m.App.Service); err != nil {
		return nil, err
	}
	project := env.ID()

	images := standImages(cfg, project)
	services := mapping()
	for _, name := range slices.Sorted(maps.Keys(cfg.Services)) {
		n := service(env, cfg, name)
		if image, ok := images[cfg.Services[name].Image]; ok {
			n.Content = slices.Insert(n.Content, 0, str("image"),
				literal(image))
		}
		add(services, name, n)
	}
	doc := mapping()
	add(doc, "services", services)

	addFilled(doc, "networks", dropNames(cfg.Networks, project))
	addFilled(doc, "volumes", dropNames(cfg.Volumes, project))
	return encode(doc, project, "override file")
}

// encode returns the compose file doc of the stand id; what names the file
// in errors. A doc without a head comment gets one that says who wrote it.
func encode(doc *yaml.Node, id, what string) ([]byte, error) {
	if doc.HeadComment == "" {
		doc.HeadComment = "Written by stend for the stand " + id +
			" on every up: edits are lost."
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return buf.Bytes(), nil
}

// service returns the changes to the service name of the compose files.
func service(env *environ.Env, cfg *Config, name string) *yaml.Node {
	m, s := env.Manifest, cfg.Services[name]
	n := mapping()
	dropped := fixed(s.ContainerName, env.ID())
	if dropped {
		add(n, "container_name", reset())
	}
	if len(s.Ports) > 0 && !env.FixedPorts {
		add(n, "ports", ephemeral(s.Ports))
	}
	if dropped {
		addFilled(n, "networks", aliasNetworks(name, s, cfg.Networks))
	}
	add(n, "labels", managed())

	switch {
	case name == m.App.Service && env.Cover:
		dir := coverDir(m)
		vars := mapping()
		add(vars, "GOCOVERDIR", str(dir))
		add(n, "environment", vars)
		add(n, "volumes", seq(bind(env.CoverDir(), dir, false)))
	case name == m.Stend.Service:
		add(n, "volumes", seq(reportMounts(env)...))
	}
	return n
}

// reportMounts returns the mounts of the sidecar that show the reports of
// the stand in the UI: its report directory and, with env.Cover, its
// coverage report.
func reportMounts(env *environ.Env) []*yaml.Node {
	mounts := []*yaml.Node{bind(env.ReportDir(), hostReportTarget, true)}
	if env.Cover {
		mounts = append(mounts, bind(env.CoverReportDir(), coverReportTarget,
			true))
	}
	return mounts
}

// standImages returns the images that the stand id builds, each with the
// image it gets in the stand: the tag id in place of the tag of the compose
// files. A build tags the image the files name, so copies that build it
// from other sources would take each other's image: the application that
// app-env recreates would run the code of the copy built last. A service
// that runs such an image without building it gets the tag of the stand
// too. An image named by its digest is not built.
func standImages(cfg *Config, id string) map[string]string {
	images := map[string]string{}
	for _, s := range cfg.Services {
		if s.Build == nil || s.Image == "" || strings.Contains(s.Image, "@") {
			continue
		}
		repo := s.Image
		colon, slash := strings.LastIndexByte(repo, ':'), strings.LastIndexByte(repo, '/')
		if colon > slash {
			repo = repo[:colon]
		}
		images[s.Image] = repo + ":" + id
	}
	return images
}

// managed returns the labels that mark a service of a stand.
func managed() *yaml.Node {
	labels := mapping()
	add(labels, environ.ManagedLabel, str("true"))
	return labels
}

// aliasNetworks returns the networks of the service name whose container
// name is dropped, each with that name as an alias: the containers of the
// stand may still reach the service by it. External networks get no alias:
// every copy of the stand joins them, and a name there would lead to any of
// the copies. A service in the network of another container has no aliases.
func aliasNetworks(name string, s Service, networks map[string]Resource) *yaml.Node {
	n := mapping()
	if s.NetworkMode != "" || s.ContainerName == name {
		return n
	}
	for _, network := range slices.Sorted(maps.Keys(s.Networks)) {
		a := s.Networks[network]
		aliased := a != nil && slices.Contains(a.Aliases, s.ContainerName)
		if aliased || networks[network].External {
			continue
		}
		attach := mapping()
		add(attach, "aliases", seq(str(s.ContainerName)))
		add(n, network, attach)
	}
	return n
}

// coverDir returns the directory of the coverage counters in the
// application's container.
func coverDir(m *manifest.Manifest) string {
	if m.Coverage == nil {
		return manifest.DefaultCoverDir
	}
	return cmp.Or(m.Coverage.Dir, manifest.DefaultCoverDir)
}

// ephemeral returns the ports of a service published on 127.0.0.1 on ports
// Docker chooses, one for each target port and protocol: a target published
// on a range of ports or on several ports gets one port. The list replaces
// the ports of the compose files: compose would add it to them.
func ephemeral(ports []Port) *yaml.Node {
	n := seq()
	n.Tag = "!override"
	var seen []string
	for _, p := range ports {
		v := "127.0.0.1::" + strconv.Itoa(p.Target)
		if p.Protocol != "" && p.Protocol != "tcp" {
			v += "/" + p.Protocol
		}
		if !slices.Contains(seen, v) {
			seen = append(seen, v)
			n.Content = append(n.Content, str(v))
		}
	}
	return n
}

// fixed tells whether a container, network or volume name is fixed by the
// compose files rather than owned by the compose project. A name owned by
// the project is the project, or starts with it and a character that is not
// a letter or a digit, as orders-api-db or orders-api_default of the project
// orders-api: it differs between copies of a stand already. orders-api2-db
// is fixed. An empty name is not.
func fixed(name, project string) bool {
	rest, ok := strings.CutPrefix(name, project)
	switch {
	case name == "":
		return false
	case !ok:
		return true
	case rest == "":
		return false
	}
	c := rest[0]
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

// bind returns a bind mount of the long syntax.
func bind(source, target string, readOnly bool) *yaml.Node {
	n := mapping()
	add(n, "type", str("bind"))
	add(n, "source", str(source))
	add(n, "target", str(target))
	if readOnly {
		add(n, "read_only", boolean(true))
	}
	return n
}

// dropNames returns the changes that drop the fixed names of resources, the
// networks or the volumes of the compose files, for the compose project.
func dropNames(resources map[string]Resource, project string) *yaml.Node {
	changes := mapping()
	for _, key := range slices.Sorted(maps.Keys(resources)) {
		if r := resources[key]; !r.External && fixed(r.Name, project) {
			drop := mapping()
			add(drop, "name", reset())
			add(changes, key, drop)
		}
	}
	return changes
}

// reset is !reset null: the key goes, as if the files before never set it.
func reset() *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!reset", Value: "null"}
}

func str(v string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}
}

// literal returns a string that compose does not expand: the values of the
// manifest are expanded already, and a $ left in them is meant as is.
func literal(v string) *yaml.Node {
	return str(strings.ReplaceAll(v, "$", "$$"))
}

func boolean(v bool) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(v)}
}

func integer(v int) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(v)}
}

func mapping() *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode}
}

func seq(items ...*yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.SequenceNode, Content: items}
}

// add adds key and its value to the mapping m.
func add(m *yaml.Node, key string, v *yaml.Node) {
	m.Content = append(m.Content, str(key), v)
}

// addFilled is add for a mapping or a list v that may be empty: then it adds
// nothing.
func addFilled(m *yaml.Node, key string, v *yaml.Node) {
	if len(v.Content) > 0 {
		add(m, key, v)
	}
}
