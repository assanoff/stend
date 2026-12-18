package manifest

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRepoName(t *testing.T) {
	tests := []struct {
		url, want string
	}{
		{"https://git.example.org/shop/orders-api.git", "orders-api"},
		{"https://git.example.org/shop/orders-api", "orders-api"},
		{"https://git.example.org/shop/orders-api.git/", "orders-api"},
		{"https://user@git.example.org:8443/a/b/c/orders-api.git", "orders-api"},
		{"git@git.example.org:shop/orders-api.git", "orders-api"},
		{"git@git.example.org:orders-api.git", "orders-api"},
		{"git.example.org:shop/orders-api", "orders-api"},
		{"ssh://git@git.example.org:2222/shop/orders-api.git", "orders-api"},
		{"file:///srv/git/orders-api.git", "orders-api"},
	}
	for _, tt := range tests {
		got, err := repoName(tt.url)
		if err != nil || got != tt.want {
			t.Errorf("repoName(%q) = %q, %v; want %q", tt.url, got, err, tt.want)
		}
	}

	for _, bad := range []string{
		"", "orders-api", "/srv/git/orders-api.git", "https://git.example.org",
		"https://git.example.org/", "https://git.example.org/..",
		"git@git.example.org:", "git@git.example.org:.git", "https://%zz/x",
	} {
		if got, err := repoName(bad); err == nil {
			t.Errorf("repoName(%q) = %q, want an error", bad, got)
		}
	}
}

func TestHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("STEND_HOME", "")
	if got, err := Home(); err != nil || got != filepath.Join(home, ".stend") {
		t.Errorf("Home() = %q, %v; want ~/.stend", got, err)
	}

	t.Chdir(home)
	t.Setenv("STEND_HOME", "elsewhere")
	if got, err := Home(); err != nil || got != filepath.Join(home, "elsewhere") {
		t.Errorf("Home() = %q, %v; want $STEND_HOME as an absolute path", got, err)
	}
}

func TestLoadConfig(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	home := filepath.Join(user, "stend-home")
	writeFile(t, filepath.Join(home, "config.yaml"), `sources_dir: ~/src
sources:
  billing: ~/src/billing-service
  orders-api: /srv/orders-api/
  payments: clones/payments
`)

	c, err := LoadConfig(home)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if want := filepath.Join(user, "src"); c.SourcesDir != want {
		t.Errorf("sources_dir = %q, want %q", c.SourcesDir, want)
	}
	want := map[string]string{
		"billing":    filepath.Join(user, "src", "billing-service"),
		"orders-api": "/srv/orders-api",
		"payments":   filepath.Join(home, "clones", "payments"),
	}
	for project, dir := range want {
		if c.Sources[project] != dir {
			t.Errorf("sources.%s = %q, want %q", project, c.Sources[project], dir)
		}
	}
}

func TestLoadConfig_EmptyAndMissing(t *testing.T) {
	home := t.TempDir()
	c, err := LoadConfig(home)
	if err != nil || c.SourcesDir != "" || len(c.Sources) != 0 {
		t.Errorf("missing config: %+v, %v", c, err)
	}
	writeFile(t, filepath.Join(home, "config.yaml"), "# nothing yet\n")
	c, err = LoadConfig(home)
	if err != nil || c.SourcesDir != "" || len(c.Sources) != 0 {
		t.Errorf("empty config: %+v, %v", c, err)
	}
}

func TestLoadConfig_Errors(t *testing.T) {
	tests := []struct {
		name, content, want string
	}{
		{"unknown key", "source_dir: ~/src\n", "field source_dir not found"},
		{"wrong kind", "sources: [a, b]\n", "cannot unmarshal"},
		{"bad yaml", "sources: {\n", "config.yaml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			file := filepath.Join(home, "config.yaml")
			writeFile(t, file, tt.content)
			_, err := LoadConfig(home)
			if err == nil || !strings.Contains(err.Error(), tt.want) ||
				!strings.HasPrefix(err.Error(), file) {
				t.Errorf("LoadConfig = %v, want an error of %s with %q",
					err, file, tt.want)
			}
		})
	}
}

// sourceFixture is the project orders-api in <tmp>/tests/orders-api, with
// the directories <tmp>/flag, local, machine, shared and clones/orders-api
// for the places a source can come from.
type sourceFixture struct {
	tmp string
}

func newSourceFixture(t *testing.T) sourceFixture {
	t.Helper()
	f := sourceFixture{tmp: t.TempDir()}
	for _, d := range []string{"flag", "local", "machine", "shared", "clones/orders-api"} {
		mkdir(t, filepath.Join(f.tmp, d))
	}
	return f
}

// fill replaces <tmp> in s.
func (f sourceFixture) fill(s string) string {
	return strings.ReplaceAll(s, "<tmp>", f.tmp)
}

// config returns c with <tmp> filled in; nil stays nil.
func (f sourceFixture) config(c *Config) *Config {
	if c == nil {
		return nil
	}
	out := &Config{file: c.file, SourcesDir: f.fill(c.SourcesDir)}
	if dir, ok := c.Sources["orders-api"]; ok {
		out.Sources = map[string]string{"orders-api": f.fill(dir)}
	}
	return out
}

// project writes the files of the project and loads it.
func (f sourceFixture) project(t *testing.T, files map[string]string) *Manifest {
	t.Helper()
	root := filepath.Join(f.tmp, "tests", "orders-api")
	for name, content := range files {
		writeFile(t, filepath.Join(root, name), content)
	}
	p, err := Find(root)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return m
}

const (
	sourceHead = "project: orders-api\napp: { service: app, port: 8080 }\n"
	gitSource  = "source: { git: git@git.example.org:shop/orders-api.git }\n"
	httpSource = "source: { git: https://git.example.org/shop/orders-api.git }\n"
	sharedPath = "source: ../../shared\n"
	localPath  = "source: ../../local\n"
)

func TestSourceDir_Order(t *testing.T) {
	machine := &Config{
		SourcesDir: "<tmp>/clones",
		Sources:    map[string]string{"orders-api": "<tmp>/machine"},
	}
	clones := &Config{SourcesDir: "<tmp>/clones"}
	tests := []struct {
		name  string
		flag  string
		files map[string]string
		cfg   *Config
		want  string
	}{
		{
			name: "--source first",
			flag: "<tmp>/flag",
			files: map[string]string{
				".stend/stend.yaml": sourceHead + sharedPath,
				".stend/local.yaml": localPath,
			},
			cfg:  machine,
			want: "<tmp>/flag",
		},
		{
			name: "then a path in local.yaml",
			files: map[string]string{
				".stend/stend.yaml": sourceHead + sharedPath,
				".stend/local.yaml": localPath,
			},
			cfg:  machine,
			want: "<tmp>/local",
		},
		{
			name:  "then sources of the config, over a path in stend.yaml",
			files: map[string]string{".stend/stend.yaml": sourceHead + sharedPath},
			cfg:   machine,
			want:  "<tmp>/machine",
		},
		{
			name:  "sources of the config also win over sources_dir",
			files: map[string]string{".stend/stend.yaml": sourceHead + gitSource},
			cfg:   machine,
			want:  "<tmp>/machine",
		},
		{
			name:  "then a path in stend.yaml",
			files: map[string]string{".stend/stend.yaml": sourceHead + sharedPath},
			cfg:   clones,
			want:  "<tmp>/shared",
		},
		{
			name: "a path in workspace.yaml counts as one of stend.yaml",
			files: map[string]string{
				"../.stend/workspace.yaml": sharedPath,
				".stend/stend.yaml":        sourceHead,
			},
			cfg:  clones,
			want: "<tmp>/shared",
		},
		{
			name:  "then sources_dir for a git@ source",
			files: map[string]string{".stend/stend.yaml": sourceHead + gitSource},
			cfg:   clones,
			want:  "<tmp>/clones/orders-api",
		},
		{
			name:  "then sources_dir for an https source",
			files: map[string]string{".stend/stend.yaml": sourceHead + httpSource},
			cfg:   clones,
			want:  "<tmp>/clones/orders-api",
		},
		{
			name: "a git source in local.yaml over a path in stend.yaml",
			files: map[string]string{
				".stend/stend.yaml": sourceHead + sharedPath,
				".stend/local.yaml": httpSource,
			},
			cfg:  clones,
			want: "<tmp>/clones/orders-api",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSourceFixture(t)
			m := f.project(t, tt.files)
			got, err := m.SourceDir(f.fill(tt.flag), f.config(tt.cfg))
			if want := f.fill(tt.want); err != nil || got != want {
				t.Errorf("SourceDir = %q, %v; want %q", got, err, want)
			}
		})
	}
}

func TestSourceDir_RelativePaths(t *testing.T) {
	f := newSourceFixture(t)
	m := f.project(t, map[string]string{".stend/stend.yaml": sourceHead + "source: .\n"})
	if got, err := m.SourceDir("", nil); err != nil || got != m.Paths.Root {
		t.Errorf("source: . = %q, %v; want the project directory", got, err)
	}

	t.Chdir(f.tmp)
	if got, err := m.SourceDir("flag", nil); err != nil || got != f.fill("<tmp>/flag") {
		t.Errorf("--source relative to the working directory: %q, %v", got, err)
	}

	t.Setenv("HOME", f.tmp)
	m = f.project(t, map[string]string{".stend/local.yaml": "source: ~/local\n"})
	if got, err := m.SourceDir("", nil); err != nil || got != f.fill("<tmp>/local") {
		t.Errorf("~/ in local.yaml: %q, %v", got, err)
	}
}

func TestSourceDir_Errors(t *testing.T) {
	const cfgFile = "/home/me/.stend/config.yaml"
	tests := []struct {
		name  string
		flag  string
		files map[string]string
		cfg   *Config
		want  string
	}{
		{
			name:  "not set",
			files: map[string]string{".stend/stend.yaml": sourceHead},
			cfg:   &Config{file: cfgFile},
			want: ".stend/stend.yaml: source: not set: set sources.orders-api in " +
				cfgFile + ", or source in .stend/local.yaml",
		},
		{
			name:  "not set, no config",
			files: map[string]string{".stend/stend.yaml": sourceHead},
			want: ".stend/stend.yaml: source: not set: set sources.orders-api in " +
				"~/.stend/config.yaml, or source in .stend/local.yaml",
		},
		{
			name: "unset in local.yaml",
			files: map[string]string{
				".stend/stend.yaml": sourceHead + sharedPath,
				".stend/local.yaml": "source:\n",
			},
			want: ".stend/local.yaml:1: source: not set",
		},
		{
			name:  "a git source without sources_dir names both places",
			files: map[string]string{".stend/stend.yaml": sourceHead + gitSource},
			cfg:   &Config{file: cfgFile},
			want: ".stend/stend.yaml:3: source.git: " +
				"git@git.example.org:shop/orders-api.git has no directory on this " +
				"machine: set sources_dir or sources.orders-api in " + cfgFile +
				", or source in .stend/local.yaml",
		},
		{
			name:  "a git source that is not cloned",
			files: map[string]string{".stend/stend.yaml": sourceHead + gitSource},
			cfg:   &Config{file: cfgFile, SourcesDir: "<tmp>/missing"},
			want: cfgFile + ": sources_dir: <tmp>/missing/orders-api: " +
				"no such directory; clone git@git.example.org:shop/orders-api.git there",
		},
		{
			name: "a git URL without a repository name",
			files: map[string]string{
				".stend/stend.yaml": sourceHead + "source: { git: https://git.example.org/ }\n",
			},
			cfg: &Config{SourcesDir: "<tmp>/clones"},
			want: `.stend/stend.yaml:3: source.git: "https://git.example.org/": ` +
				"want https://host/path/name.git or git@host:path/name.git",
		},
		{
			name:  "--source that does not exist",
			flag:  "<tmp>/missing",
			files: map[string]string{".stend/stend.yaml": sourceHead + "source: .\n"},
			want:  "--source <tmp>/missing: <tmp>/missing: no such directory",
		},
		{
			name: "a path in local.yaml that does not exist",
			files: map[string]string{
				".stend/stend.yaml": sourceHead + "source: .\n",
				".stend/local.yaml": "\nsource: ../../missing\n",
			},
			want: ".stend/local.yaml:2: source: <tmp>/missing: no such directory",
		},
		{
			name:  "a path in the config that does not exist",
			files: map[string]string{".stend/stend.yaml": sourceHead + "source: .\n"},
			cfg: &Config{
				file:    cfgFile,
				Sources: map[string]string{"orders-api": "<tmp>/missing"},
			},
			want: cfgFile + ": sources.orders-api: <tmp>/missing: no such directory",
		},
		{
			name: "a path in stend.yaml that is a file",
			files: map[string]string{
				".stend/stend.yaml": sourceHead + "source: ../../a-file\n",
				"../../a-file":      "",
			},
			want: ".stend/stend.yaml:3: source: <tmp>/a-file: not a directory",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSourceFixture(t)
			m := f.project(t, tt.files)
			got, err := m.SourceDir(f.fill(tt.flag), f.config(tt.cfg))
			want := f.fill(tt.want)
			if err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("SourceDir = %q, %v\nwant an error starting with %q",
					got, err, want)
			}
		})
	}
}
