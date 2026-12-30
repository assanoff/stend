package compose

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v4"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/manifest"
)

// ImageRepo is the repository of the images of stend releases: the image
// ImageRepo:X.Y.Z holds stend vX.Y.Z and hurl.
const ImageRepo = "ghcr.io/assanoff/stend"

// sidecarFile is the compose file of a generated sidecar, in the state
// directory of the stand next to the override file.
const sidecarFile = "sidecar.yml"

const (
	// workDir is the working directory of stend serve in the image: the
	// modules read their files there, and the tests are mounted there.
	workDir = "/opt/stend"
	// dockerSocket is the Docker socket of the host, for stend.docker.
	dockerSocket = "/var/run/docker.sock"
	// consumerFile lists the consumers of the consumer module.
	consumerFile = "consumer-config.yml"
	// mockPort is the port of the mock engine of stend serve: the stubbed
	// services are reached there, by the names of stend.aliases.
	mockPort = 8080
)

// modulesLabel holds a hash of the module files of a generated sidecar. stend
// serve reads them only when it starts, and compose does not look into them:
// with the label it recreates the sidecar when one of them changes.
const modulesLabel = "stend.io/modules"

// dirsLabel names the directories of the project a generated sidecar mounts,
// as mountedDirs gives them. A mount holds on to the directory, not to its
// path: when tests/ is removed and made again, as by a switch of branches,
// the container keeps the old one. With the label compose recreates the
// sidecar on the next up, and Services tells which were replaced.
const dirsLabel = "stend.io/dirs"

// The health check of a generated sidecar in its compose file: compose
// runs it every healthInterval, and the sidecar is unhealthy after
// healthRetries checks that failed or took longer than healthTimeout.
const (
	healthInterval = "1s"
	healthTimeout  = "3s"
	healthRetries  = 30
)

// module is a module of the sidecar that a file in its working directory
// turns on: an env file with all of keys, written from a map of the
// manifest's stend.
type module struct {
	key      string   // of the manifest
	file     string   // in the working directory and in the state directory
	keys     []string // of the file; the module needs all of them
	optional []string // of the file; written only when the manifest sets them
	// defaults are the values of the server's official image, which a
	// stand rarely changes.
	defaults map[string]string
	values   func(s *manifest.Stend) map[string]string
}

// modules are the modules with an env file, as stend serve reads them.
var modules = []module{
	{
		key:      "stend.postgres",
		file:     "postgres.env",
		keys:     []string{"DB_HOST", "DB_PORT", "DB_USER", "DB_PASS", "DB_NAME"},
		defaults: map[string]string{"DB_PORT": "5432"},
		values: func(s *manifest.Stend) map[string]string {
			return s.Postgres
		},
	},
	{
		key:  "stend.rabbitmq",
		file: "rabbitmq.env",
		keys: []string{"EVENTSOURCE_HOST", "EVENTSOURCE_PORT", "EVENTSOURCE_USER", "EVENTSOURCE_PASSWORD"},
		defaults: map[string]string{
			"EVENTSOURCE_PORT":     "5672",
			"EVENTSOURCE_USER":     "guest",
			"EVENTSOURCE_PASSWORD": "guest",
		},
		values: func(s *manifest.Stend) map[string]string {
			return s.Rabbitmq
		},
	},
	{
		key:  "stend.centrifugo",
		file: "centrifugo.env",
		keys: []string{"CENTRIFUGO_WS_URL", "CENTRIFUGO_TOKEN_SECRET", "CENTRIFUGO_SUBSCRIPTION_SECRET"},
		values: func(s *manifest.Stend) map[string]string {
			return s.Centrifugo
		},
	},
	{
		key:      "stend.grpc",
		file:     "grpc.env",
		keys:     []string{"GRPC_TARGET"},
		optional: []string{"GRPC_DESCRIPTORS"},
		values: func(s *manifest.Stend) map[string]string {
			return s.GRPC
		},
	},
}

// ModuleKeys returns the keys of the module of the sidecar that the key of
// the manifest turns on, such as stend.postgres, in the order of its env
// file, without the optional ones; nil for a key of no module. A key the
// stand rarely changes has a default.
func ModuleKeys(key string) []string {
	for _, md := range modules {
		if md.key == key {
			return slices.Clone(md.keys)
		}
	}
	return nil
}

var release = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// SidecarImage returns the image of a generated sidecar: stend.image, else
// the image of the release of this binary, whose version is version. Only
// a release has an image: not a (devel) build, nor a pseudo-version.
func SidecarImage(m *manifest.Manifest, version string) (string, error) {
	if m.Stend.Image != "" {
		return m.Stend.Image, nil
	}
	image, ok := ReleaseImage(version)
	if !ok {
		return "", m.Problem("stend.image",
			"required: this stend is %s, not a release, and has no image of its own; set it to an image of stend",
			version)
	}
	return image, nil
}

// ReleaseImage returns the image of stend version: only a release vX.Y.Z
// has one, not a (devel) build, nor a pseudo-version.
func ReleaseImage(version string) (string, bool) {
	if !release.MatchString(version) {
		return "", false
	}
	return ImageRepo + ":" + strings.TrimPrefix(version, "v"), true
}

// writeSidecar adds the stend sidecar to the stand env, whose compose files
// give cfg, when they do not describe it (service stend.service). It writes
// the module files of the sidecar and its compose file, sidecarFile, into
// env.StateDir(); the commands of the stand take that file after the
// override file. A described sidecar is used as is: writeSidecar removes
// what an earlier generated sidecar left. version is the version of this
// binary, for the image.
func writeSidecar(env *environ.Env, cfg *Config, version string) error {
	m, dir := env.Manifest, env.StateDir()
	names := []string{sidecarFile, consumerFile}
	for _, md := range modules {
		names = append(names, md.file)
	}
	files := map[string][]byte{}
	if _, described := cfg.Services[m.Stend.Service]; !described {
		image, imageErr := SidecarImage(m, version)
		mods, modErr := moduleFiles(m)
		err := errors.Join(imageErr, modErr, sidecarProblems(m, cfg))
		if err != nil {
			return err
		}
		data, err := sidecar(env, cfg, image, mods)
		if err != nil {
			return err
		}
		maps.Copy(files, mods)
		files[sidecarFile] = data
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	for _, name := range names {
		path := filepath.Join(dir, name)
		data, ok := files[name]
		if !ok {
			err := os.Remove(path)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		if err := writePrivate(path, data); err != nil {
			return err
		}
	}
	return nil
}

// writePrivate writes a file only its owner may read: module files hold
// passwords. The container runs as root and reads it all the same.
func writePrivate(path string, data []byte) error {
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// sidecar returns the compose file of the generated sidecar of the stand
// env, whose compose files give cfg. It mounts the module files, given by
// name, from the state directory. The sidecar
//
//   - runs image with the API on stend.port, published like the ports of
//     the override file, and the mock engine on mockPort inside the stand;
//   - mounts tests/, mocks/ and scenarios/ of dir that exist, the reports
//     of the stand, the module files and, with stend.docker, the Docker
//     socket;
//   - joins the networks of the application that are not external, with
//     stend.aliases: names of the stubbed services. On an external network
//     the names would lead to the sidecar of any copy of the stand;
//   - gets vars as HURL_VAR_*, for the runs started in the UI;
//   - waits for what the application waits for, and the application waits
//     until the sidecar is healthy.
func sidecar(env *environ.Env, cfg *Config, image string, files map[string][]byte) ([]byte, error) {
	m := env.Manifest
	app := cfg.Services[m.App.Service]
	port := strconv.Itoa(m.Stend.Port)

	sidecarService := mapping()
	add(sidecarService, "image", literal(image))
	addFilled(sidecarService, "depends_on", dependencies(app))
	add(sidecarService, "environment", sidecarVars(env))
	published := "127.0.0.1::" + port
	if env.FixedPorts {
		published = "127.0.0.1:" + port + ":" + port
	}
	add(sidecarService, "ports", seq(str(published)))
	addFilled(sidecarService, "networks", sidecarNetworks(m, app, cfg.Networks))
	add(sidecarService, "volumes", sidecarMounts(env, files))
	health := mapping()
	add(health, "test", seq(str("CMD"), str("wget"), str("-q"), str("-O"),
		str("/dev/null"), str("http://localhost:"+port+sidecarHealth)))
	add(health, "interval", str(healthInterval))
	add(health, "timeout", str(healthTimeout))
	add(health, "retries", integer(healthRetries))
	add(sidecarService, "healthcheck", health)
	labels := managed()
	if len(files) > 0 {
		add(labels, modulesLabel, str(hashFiles(files)))
	}
	if dirs := mountedDirs(m); dirs != "" {
		add(labels, dirsLabel, str(dirs))
	}
	add(sidecarService, "labels", labels)

	healthy := mapping()
	add(healthy, "condition", str("service_healthy"))
	waits := mapping()
	add(waits, m.Stend.Service, healthy)
	appChanges := mapping()
	add(appChanges, "depends_on", waits)

	services := mapping()
	if m.App.Service < m.Stend.Service {
		add(services, m.App.Service, appChanges)
		add(services, m.Stend.Service, sidecarService)
	} else {
		add(services, m.Stend.Service, sidecarService)
		add(services, m.App.Service, appChanges)
	}
	doc := mapping()
	add(doc, "services", services)
	return encode(doc, env.ID(), "sidecar file")
}

// sidecarVars returns the environment of the generated sidecar of the stand
// env.
func sidecarVars(env *environ.Env) *yaml.Node {
	m := env.Manifest
	vars := mapping()
	for _, k := range slices.Sorted(maps.Keys(m.Vars)) {
		add(vars, "HURL_VAR_"+k, literal(m.Vars[k]))
	}
	if m.Stend.Docker {
		add(vars, "STEND_DOCKER_PROJECT", literal(env.ID()))
	}
	mocks := filepath.Join(m.Path(m.Dir), "mocks", "mocks.yml")
	if fi, err := os.Stat(mocks); err == nil && fi.Mode().IsRegular() {
		add(vars, "STEND_INITIAL_MOCKS", str(workDir+"/mocks/mocks.yml"))
	}
	add(vars, "STEND_PORT", str(strconv.Itoa(m.Stend.Port)))
	return vars
}

// sidecarNetworks returns the networks of the generated sidecar: those of
// the application app that are not external, with the aliases of m.
func sidecarNetworks(m *manifest.Manifest, app Service,
	networks map[string]Resource) *yaml.Node {
	aliases := seq()
	for _, a := range m.Stend.Aliases {
		aliases.Content = append(aliases.Content, literal(a))
	}
	joined := mapping()
	for _, name := range slices.Sorted(maps.Keys(app.Networks)) {
		if networks[name].External {
			continue
		}
		attach := mapping()
		addFilled(attach, "aliases", aliases)
		add(joined, name, attach)
	}
	return joined
}

// sidecarMounts returns the mounts of the generated sidecar of the stand
// env, whose module files are files.
func sidecarMounts(env *environ.Env, files map[string][]byte) *yaml.Node {
	m := env.Manifest
	var mounts []*yaml.Node
	for _, sub := range sidecarDirs {
		src := filepath.Join(m.Path(m.Dir), sub)
		if fi, err := os.Stat(src); err == nil && fi.IsDir() {
			mounts = append(mounts, bind(src, workDir+"/"+sub, false))
		}
	}
	mounts = append(mounts, reportMounts(env)...)
	for _, f := range slices.Sorted(maps.Keys(files)) {
		mounts = append(mounts,
			bind(filepath.Join(env.StateDir(), f), workDir+"/"+f, true))
	}
	if m.Stend.Docker {
		mounts = append(mounts, bind(dockerSocket, dockerSocket, false))
	}
	return seq(mounts...)
}

// mountedDirs returns those of sidecarDirs the project m has, each with its
// inode, "mocks:12 tests:34", for dirsLabel. The device is left out: that of
// a btrfs changes with a restart of the machine.
func mountedDirs(m *manifest.Manifest) string {
	var dirs []string
	for _, sub := range sidecarDirs {
		fi, err := os.Stat(filepath.Join(m.Path(m.Dir), sub))
		if err == nil && fi.IsDir() {
			dirs = append(dirs, sub+":"+inode(fi))
		}
	}
	slices.Sort(dirs)
	return strings.Join(dirs, " ")
}

// replacedDirs returns the names of the directories in which had and now,
// both of mountedDirs, differ, sorted.
func replacedDirs(had, now string) []string {
	before, after := strings.Fields(had), strings.Fields(now)
	var names []string
	for _, d := range slices.Concat(before, after) {
		if slices.Contains(before, d) && slices.Contains(after, d) {
			continue
		}
		name, _, _ := strings.Cut(d, ":")
		names = append(names, name)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// hashFiles returns a hash of the names and the contents of files.
func hashFiles(files map[string][]byte) string {
	h := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		_, _ = fmt.Fprintf(h, "%s %d\n%s", name, len(files[name]), files[name])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// sidecarProblems reports what keeps a generated sidecar of the project m,
// whose compose files give cfg, from serving the stand: its API on
// stend.port, where its mock engine is, or no network of the application
// to join, so that the application and the tests would not reach it.
func sidecarProblems(m *manifest.Manifest, cfg *Config) error {
	var errs []error
	if m.Stend.Port == mockPort {
		errs = append(errs, m.Problem("stend.port", "%d is the port of the "+
			"mock engine of a generated sidecar: choose another, such as %d",
			mockPort, manifest.DefaultStendPort))
	}
	app, ok := cfg.Services[m.App.Service]
	own := slices.ContainsFunc(slices.Collect(maps.Keys(app.Networks)),
		func(n string) bool { return !cfg.Networks[n].External })
	if ok && !own {
		has := "only external networks"
		if app.NetworkMode != "" {
			has = "network_mode " + app.NetworkMode
		}
		errs = append(errs, m.Problem("app.service",
			"%s has %s in the compose files, and a generated sidecar joins the networks of the application that are not external: give it a network of the stand, or describe the sidecar in the compose files",
			m.App.Service, has))
	}
	return errors.Join(errs...)
}

// dependencies returns the depends_on of the sidecar: the services the
// application waits for, with the same conditions.
func dependencies(app Service) *yaml.Node {
	deps := mapping()
	for _, name := range slices.Sorted(maps.Keys(app.DependsOn)) {
		d := app.DependsOn[name]
		n := mapping()
		add(n, "condition", str(cmp.Or(d.Condition, "service_started")))
		if !d.Required {
			add(n, "required", boolean(false))
		}
		add(deps, name, n)
	}
	return deps
}

// moduleFiles returns the module files of the generated sidecar by name:
// an env file for every module set in the manifest, and the consumers.
// Unknown and missing keys are errors, all of them at once.
func moduleFiles(m *manifest.Manifest) (map[string][]byte, error) {
	files := map[string][]byte{}
	var errs []error
	for _, md := range modules {
		values := md.values(&m.Stend)
		if len(values) == 0 {
			continue
		}
		data, err := envFile(m, md, values)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		files[md.file] = data
	}
	if c := m.Stend.Consumers; len(c) > 0 {
		if len(m.Stend.Rabbitmq) == 0 {
			errs = append(errs, m.Problem("stend.consumers",
				"the consumers need stend.rabbitmq"))
		}
		data, err := consumers(c)
		if err != nil {
			errs = append(errs, err)
		}
		files[consumerFile] = data
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return files, nil
}

// envFile returns the env file of the module md with values.
func envFile(m *manifest.Manifest, md module,
	values map[string]string) ([]byte, error) {
	var errs []error
	known := slices.Concat(md.keys, md.optional)
	for _, k := range slices.Sorted(maps.Keys(values)) {
		if !slices.Contains(known, k) {
			errs = append(errs, m.Problem(md.key+"."+k,
				"unknown key; the keys are %s", strings.Join(known, ", ")))
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Written by stend from %s of the manifest on every up: "+
		"edits are lost.\n", md.key)
	for _, k := range known {
		v, ok := values[k]
		if !ok {
			v = md.defaults[k]
		}
		if v == "" {
			if !slices.Contains(md.optional, k) {
				errs = append(errs, m.Problem(md.key+"."+k, "required"))
			}
			continue
		}
		ev, ok := envValue(v)
		if !ok {
			errs = append(errs, m.Problem(md.key+"."+k,
				`a value that ends in " or \ cannot hold a space in %s`, md.file))
			continue
		}
		fmt.Fprintf(&b, "%s=%s\n", k, ev)
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return []byte(b.String()), nil
}

// envValue returns v as a value of an env file that godotenv, the reader of
// stend serve, reads back as v: in double quotes with escapes, or bare when
// v ends in a quote or a backslash, which godotenv's double quotes cannot
// end in. A bare value cannot hold spaces or start with a quote; ok is
// false for such a v.
func envValue(v string) (_ string, ok bool) {
	if !strings.HasSuffix(v, `"`) && !strings.HasSuffix(v, `\`) {
		r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`,
			"\n", `\n`, "\r", `\r`)
		return `"` + r.Replace(v) + `"`, true
	}
	if strings.ContainsFunc(v, unicode.IsSpace) || v[0] == '"' || v[0] == '\'' {
		return "", false
	}
	return strings.ReplaceAll(v, "$", `\$`), true
}

// consumers returns consumer-config.yml with the consumers cs, the keys
// of the manifest as the consumer module reads them; it fills what is left
// out.
func consumers(cs []manifest.Consumer) ([]byte, error) {
	file := struct {
		Consumers []manifest.Consumer `yaml:"consumers"`
	}{cs}
	var doc yaml.Node
	if err := doc.Encode(file); err != nil {
		return nil, fmt.Errorf("%s: %w", consumerFile, err)
	}
	doc.HeadComment = "Written by stend from stend.consumers of the " +
		"manifest on every up: edits are lost."
	return encode(&doc, "", consumerFile)
}
