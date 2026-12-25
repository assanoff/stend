package manifest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The variables of the environment that change where stend keeps its own
// files and what the commands that test a project do. The agent hands its
// children exactly these.
const (
	// HomeVar is the directory of stend's own files, in place of ~/.stend.
	HomeVar = "STEND_HOME"
	// ManifestVar turns the manifest off for the commands that test a
	// project: with STEND_MANIFEST=0 they test it as a project without
	// one, to compare both ways during a migration.
	ManifestVar = "STEND_MANIFEST"
	// HistoryVar turns the history off: with STEND_HISTORY=0 stend suite
	// records nothing, as a CI job without a server should, whose history
	// would go with it.
	HistoryVar = "STEND_HISTORY"
)

// Home returns the directory of stend's own files: $STEND_HOME, else
// ~/.stend.
func Home() (string, error) {
	if h := os.Getenv(HomeVar); h != "" {
		return filepath.Abs(h)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".stend"), nil
}

// Config is config.yaml in stend's home directory: the settings of this
// machine.
type Config struct {
	// SourcesDir holds the clones of git sources: { git: .../orders-api.git }
	// is looked up as <SourcesDir>/orders-api.
	SourcesDir string `yaml:"sources_dir"`
	// Sources maps a project to the directory of its sources, for a
	// directory with another name.
	Sources map[string]string `yaml:"sources"`

	file string // where it was read from
}

// LoadConfig reads config.yaml in the home directory. A missing file is an
// empty config. Paths may start with ~/; relative paths are relative to the
// home directory.
func LoadConfig(home string) (*Config, error) {
	c := &Config{file: filepath.Join(home, "config.yaml")}
	data, err := os.ReadFile(c.file)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(c); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", c.file, err)
	}
	if c.SourcesDir != "" {
		if c.SourcesDir, err = absPath(c.SourcesDir, home); err != nil {
			return nil, fmt.Errorf("%s: sources_dir: %w", c.file, err)
		}
	}
	for project, dir := range c.Sources {
		if c.Sources[project], err = absPath(dir, home); err != nil {
			return nil, fmt.Errorf("%s: sources.%s: %w", c.file, project, err)
		}
	}
	return c, nil
}

// name returns the path of the config file for messages.
func (c *Config) name() string {
	if c.file == "" {
		return "~/.stend/config.yaml"
	}
	return c.file
}

// absPath resolves ~/ to the user's home directory and a relative path
// against dir; with an empty dir, against the working directory.
func absPath(p, dir string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = filepath.Join(home, p[1:])
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	return filepath.Abs(p)
}

// sourceFlagHint ends the errors of sources that nothing on this machine
// names: stend check shows them too, and has no --source itself.
const sourceFlagHint = "or give --source DIR to stend up or stend test"

// SourceDir returns the directory of the application's sources, where the
// build commands run. The first that is set wins:
//
//  1. flag, the value of --source of stend up and stend test, relative to
//     the working directory;
//  2. a path in .stend/local.yaml;
//  3. sources.<project> in the config;
//  4. a path in .stend/stend.yaml or .stend/workspace.yaml;
//  5. for { git: <url> }, the directory named after the repository in
//     sources_dir of the config.
//
// The directory must exist: stend does not clone. cfg may be nil. Call it
// after Expand.
func (m *Manifest) SourceDir(flag string, cfg *Config) (string, error) {
	if cfg == nil {
		cfg = &Config{}
	}
	fromLocal := m.Origin("source").File == m.Paths.Local()
	var dir string
	var err error
	var fail func(format string, args ...any) error
	switch {
	case flag != "":
		dir, err = absPath(flag, "")
		fail = func(format string, args ...any) error {
			return fmt.Errorf("--source %s: %s", flag, fmt.Sprintf(format, args...))
		}
	case m.Source.Path != "" && fromLocal:
		dir, err = absPath(m.Source.Path, m.Paths.Root)
		fail = m.sourceProblem
	case cfg.Sources[m.Project] != "":
		dir = cfg.Sources[m.Project]
		fail = func(format string, args ...any) error {
			return fmt.Errorf("%s: sources.%s: %s", cfg.name(), m.Project,
				fmt.Sprintf(format, args...))
		}
	case m.Source.Path != "":
		dir, err = absPath(m.Source.Path, m.Paths.Root)
		fail = m.sourceProblem
	case m.Source.Git != "" && cfg.SourcesDir != "":
		var name string
		if name, err = repoName(m.Source.Git); err != nil {
			return "", m.Problem("source.git", "%v", err)
		}
		dir = filepath.Join(cfg.SourcesDir, name)
		fail = func(format string, args ...any) error {
			return fmt.Errorf("%s: sources_dir: %s; clone %s there", cfg.name(),
				fmt.Sprintf(format, args...), m.Source.Git)
		}
	case m.Source.Git != "":
		return "", m.Problem("source.git",
			"%s has no directory on this machine: set sources_dir or "+
				"sources.%s in %s, or source in %s, %s", m.Source.Git,
			m.Project, cfg.name(), m.Paths.Rel(m.Paths.Local()),
			sourceFlagHint)
	default:
		return "", m.Problem("source", "not set: set sources.%s in %s, "+
			"or source in %s, %s", m.Project, cfg.name(),
			m.Paths.Rel(m.Paths.Local()), sourceFlagHint)
	}
	if err != nil {
		return "", fail("%v", err)
	}
	fi, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", fail("%s: no such directory", dir)
	case err != nil:
		return "", fail("%v", err)
	case !fi.IsDir():
		return "", fail("%s: not a directory", dir)
	}
	return dir, nil
}

// sourceProblem reports a bad source path with the file it comes from.
func (m *Manifest) sourceProblem(format string, args ...any) error {
	return m.Problem("source", format, args...)
}

// scpURL is the short form of an ssh URL: [user@]host:path.
var scpURL = regexp.MustCompile(`^(?:[^@/]+@)?[^:/]+:(.+)$`)

// repoName returns the name of the repository of a git URL:
// https://git.example.org/shop/orders-api.git and
// git@git.example.org:shop/orders-api.git both give orders-api.
func repoName(u string) (string, error) {
	var p string
	if strings.Contains(u, "://") {
		if pu, err := url.Parse(u); err == nil {
			p = pu.Path
		}
	} else if sm := scpURL.FindStringSubmatch(u); sm != nil {
		p = sm[1]
	}
	p = strings.TrimSuffix(strings.Trim(p, "/"), ".git")
	name := path.Base(p)
	if p == "" || name == "." || name == ".." {
		return "", fmt.Errorf("%q: want https://host/path/name.git "+
			"or git@host:path/name.git", u)
	}
	return name, nil
}
