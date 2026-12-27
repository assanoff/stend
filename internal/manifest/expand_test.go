package manifest

import (
	"reflect"
	"strings"
	"testing"
)

// environ is a process environment for tests.
func environ(vars map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := vars[name]
		return v, ok
	}
}

func TestExpand(t *testing.T) {
	env := environ(map[string]string{
		"HOST": "postgres", "PORT": "5432", "EMPTY": "", "DOLLAR": "$HOME",
	})
	tests := []struct {
		in, want string
	}{
		{in: "plain value", want: "plain value"},
		{in: "${HOST}", want: "postgres"},
		{in: "${HOST}:${PORT}/db", want: "postgres:5432/db"},
		{in: "${EMPTY}", want: ""},
		{in: "${MISSING:-fallback}", want: "fallback"},
		{in: "${EMPTY:-fallback}", want: "fallback"},
		{in: "${HOST:-fallback}", want: "postgres"},
		{in: "${MISSING:-}", want: ""},
		{in: "${MISSING:-a b && c}", want: "a b && c"},
		{in: "${MISSING:-${HOST}:${PORT}}", want: "postgres:5432"},
		{in: "${MISSING:-${ALSO:-deep}}", want: "deep"},
		{in: "${MISSING:-x:-y}", want: "x:-y"},
		{in: "$${HOST}", want: "${HOST}"},
		{in: "pa$$word", want: "pa$word"},
		{in: "$HOST and $1 and a $", want: "$HOST and $1 and a $"},
		{in: "${DOLLAR}", want: "$HOME"}, // values are not expanded again
		{in: "${MISSING:-$${HOST}}", want: "${HOST}"},
	}
	for _, tt := range tests {
		got, err := expand(tt.in, env)
		if err != nil || got != tt.want {
			t.Errorf("expand(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
		}
	}
}

func TestExpand_Errors(t *testing.T) {
	env := environ(map[string]string{"HOST": "postgres"})
	tests := []struct {
		in, want string
	}{
		{in: "${MISSING}", want: "${MISSING} is not set and has no default"},
		{in: "x ${HOST} ${MISSING}", want: "${MISSING} is not set"},
		{in: "${MISSING:-${ALSO}}", want: "${ALSO} is not set"},
		{in: "${HOST", want: "${HOST: no closing }"},
		{in: "${A:-${B}", want: "no closing }"},
		{in: "${}", want: "${}: want ${NAME} or ${NAME:-default}"},
		{in: "${1ST}", want: "${1ST}: want ${NAME}"},
		{in: "${HOST-x}", want: "${HOST-x}: want ${NAME}"},
		{in: "${HOST:?required}", want: "${HOST:?required}: want ${NAME}"},
	}
	for _, tt := range tests {
		got, err := expand(tt.in, env)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("expand(%q) = %q, %v; want an error with %q",
				tt.in, got, err, tt.want)
		}
	}
}

func TestCheckVars(t *testing.T) {
	tests := []struct {
		in   string
		want string // in the error; empty for none
	}{
		{in: "plain"},
		{in: "${DB_PASS}"},
		{in: "p$$w ${A:-x${B}y} $HOME"},
		{in: "${A:?required}", want: "${A:?required}: want ${NAME}"},
		{in: "${A-x}", want: "${A-x}: want ${NAME}"},
		{in: "${A:-${B?x}}", want: "${B?x}: want ${NAME}"},
		{in: "${A", want: "no closing }"},
	}
	for _, tt := range tests {
		err := CheckVars(tt.in)
		switch {
		case tt.want == "" && err != nil:
			t.Errorf("CheckVars(%q) = %v", tt.in, err)
		case tt.want != "" && (err == nil ||
			!strings.Contains(err.Error(), tt.want)):
			t.Errorf("CheckVars(%q) = %v, want an error with %q",
				tt.in, err, tt.want)
		}
	}
}

func TestEnvParse(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want map[string]string
	}{
		{
			name: "comments and blank lines",
			src:  "# a comment\n\n   # indented comment\nA=1\n\n",
			want: map[string]string{"A": "1"},
		},
		{
			name: "spaces and && without quotes",
			src:  "CMD=make build && make test\nDSN = host=db user=app \n",
			want: map[string]string{
				"CMD": "make build && make test",
				"DSN": "host=db user=app",
			},
		},
		{
			name: "comment after a space, # inside a value",
			src:  "A=1 # one\nB=a#b\nC=#c\nD=\t# nothing\n",
			want: map[string]string{"A": "1", "B": "a#b", "C": "#c", "D": ""},
		},
		{
			name: "export",
			src:  "export A=1\nexport\tB=2\nexported=3\n",
			want: map[string]string{"A": "1", "B": "2", "exported": "3"},
		},
		{
			name: "single quotes are literal",
			src:  `A='a # b ${HOST} \n $$'  # comment` + "\n",
			want: map[string]string{"A": `a # b ${HOST} \n $$`},
		},
		{
			name: "double quotes: escapes and variables",
			src:  `A="x\ty\n\"q\" \\ ${HOST} \${HOST} \z # not a comment"` + "\n",
			want: map[string]string{
				"A": "x\ty\n\"q\" \\ postgres ${HOST} \\z # not a comment",
			},
		},
		{
			name: "a quoted value over several lines",
			src:  "KEY=\"-----BEGIN-----\nabc\n-----END-----\"\nNEXT='a\nb'\nLAST=1\n",
			want: map[string]string{
				"KEY":  "-----BEGIN-----\nabc\n-----END-----",
				"NEXT": "a\nb",
				"LAST": "1",
			},
		},
		{
			name: "variables from the lines above, a later line wins",
			src: "USER=app\nPASS=secret\n" +
				"DSN=postgres://${USER}:${PASS}@${HOST}/${DB:-orders}\nUSER=me\n",
			want: map[string]string{
				"USER": "me", "PASS": "secret",
				"DSN": "postgres://app:secret@postgres/orders",
			},
		},
		{
			name: "the process environment wins in variables",
			src:  "HOST=localhost\nADDR=${HOST}:5432\n",
			want: map[string]string{"HOST": "localhost", "ADDR": "postgres:5432"},
		},
		{
			name: "CRLF and a byte order mark",
			src:  "\uFEFFA=1\r\nB=\"two\"\r\n",
			want: map[string]string{"A": "1", "B": "two"},
		},
		{
			name: "empty values and keys with dots",
			src:  "A=\nB=\"\"\nC=''\nsome.key-1=x\n",
			want: map[string]string{"A": "", "B": "", "C": "", "some.key-1": "x"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &Env{
				environ: environ(map[string]string{"HOST": "postgres"}),
				vars:    map[string]string{},
			}
			if err := e.parse(tt.src); err != nil {
				t.Fatalf("parse: %v", err)
			}
			if !reflect.DeepEqual(e.vars, tt.want) {
				t.Errorf("vars:\n got %q\nwant %q", e.vars, tt.want)
			}
		})
	}
}

func TestEnvParse_Errors(t *testing.T) {
	tests := []struct {
		name, src, want string
	}{
		{name: "no =", src: "A=1\nJUST_A_NAME\n", want: "2: want KEY=value"},
		{name: "empty key", src: "=value\n", want: "1: want KEY=value"},
		{name: "bad key", src: "\n\nMY KEY=1\n", want: "3: want KEY=value"},
		{
			name: "unclosed double quote",
			src:  "A=1\nB=\"open\nstill open\n",
			want: "2: B: no closing \"",
		},
		{name: "unclosed single quote", src: "A='open\n", want: "1: A: no closing '"},
		{
			name: "text after the closing quote",
			src:  "A=\"x\"y\n",
			want: "1: A: text after the closing \"",
		},
		{
			name: "unset variable",
			src:  "A=1\nB=${NOPE}\n",
			want: "2: B: ${NOPE} is not set and has no default",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &Env{environ: environ(nil), vars: map[string]string{}}
			err := e.parse(tt.src)
			if err == nil || !strings.HasPrefix(err.Error(), tt.want) {
				t.Errorf("parse = %v, want an error starting with %q", err, tt.want)
			}
		})
	}
}

// expandProject loads a project and expands it with the process
// environment env.
func expandProject(t *testing.T, files, env map[string]string) (*Manifest, *Env, error) {
	t.Helper()
	m, err := Load(newProject(t, files))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	e, err := m.Expand(environ(env))
	return m, e, err
}

func TestManifestExpand(t *testing.T) {
	m, e, err := expandProject(t, map[string]string{
		".stend/stend.yaml": `project: orders-api
dir: ${TESTS_DIR:-e2e}
source: ${ORDERS_SRC}
env_files: [.env, "${LOCAL_ENV:-.env.local}"]
build:
  run:
    - go build ${STEND_COVER_FLAGS} -o bin/orders-api ./cmd/orders-api
  env: { GOPRIVATE: "${GOPRIVATE:-}", CGO_ENABLED: "0" }
compose:
  files: [docker-compose.yml]
  env: { DOCKERFILE: "${DOCKERFILE}" }
app: { service: app, port: 8080, health: /health }
stend:
  image: ghcr.io/assanoff/stend:${STEND_VERSION}
  aliases: ["${UPSTREAM}"]
  postgres: { DB_HOST: postgres, DB_PASS: "${DB_PASS}", DB_NAME: orders }
  consumers: [{ name: orders, exchange: "${EXCHANGE}", queue: stend.orders }]
vars: { host: "app:8080", token: "pa$$word" }
reset:
  remigrate: [{ service: "${APP:-app}", run: "psql -d ${DB_NAME}" }]
  seed: { service: "${APP:-app}", run: "psql -U ${DB_USER}" }
coverage: { packages: ./..., dir: "${COVER_DIR}" }
`,
		".env": "DB_PASS=from env\nDOCKERFILE=Dockerfile\nSTEND_VERSION=1.0.0\n" +
			"EXCHANGE=orders\nUPSTREAM=payments.internal\n",
		".env.local": "DOCKERFILE=Dockerfile.local\nCOVER_DIR=/app/covdata\n" +
			"LOCAL_ENV=ignored\nTESTS_DIR=from-file\n",
	}, map[string]string{
		"ORDERS_SRC":    "../orders-api",
		"STEND_VERSION": "1.4.0",
		"TESTS_DIR":     "",
	})
	if err != nil {
		t.Fatalf("Expand: %v", err)
	}

	checks := []struct {
		key, got, want string
	}{
		// the process environment wins; an empty value takes the default
		{"dir", m.Dir, "e2e"},
		{"source", m.Source.Path, "../orders-api"},
		{"env_files[1]", m.EnvFiles[1], ".env.local"},
		{"build.run", m.Build.Run[0],
			"go build ${STEND_COVER_FLAGS} -o bin/orders-api ./cmd/orders-api"},
		{"build.env.GOPRIVATE", m.Build.Env["GOPRIVATE"], ""},
		// a later env file wins
		{"compose.env.DOCKERFILE", m.Compose.Env["DOCKERFILE"], "Dockerfile.local"},
		{"stend.image", m.Stend.Image, "ghcr.io/assanoff/stend:1.4.0"},
		{"stend.aliases[0]", m.Stend.Aliases[0], "payments.internal"},
		{"stend.postgres.DB_PASS", m.Stend.Postgres["DB_PASS"], "from env"},
		{"stend.consumers[0].exchange", m.Stend.Consumers[0].Exchange, "orders"},
		{"vars.token", m.Vars["token"], "pa$word"},
		{"reset.remigrate[0].service", m.Reset.Remigrate[0].Service, "app"},
		{"reset.remigrate[0].run", m.Reset.Remigrate[0].Run, "psql -d ${DB_NAME}"},
		{"reset.seed.service", m.Reset.Seed.Service, "app"},
		{"reset.seed.run", m.Reset.Seed.Run, "psql -U ${DB_USER}"},
		{"coverage.dir", m.Coverage.Dir, "/app/covdata"},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.key, c.got, c.want)
		}
	}

	if v, ok := e.Lookup("DOCKERFILE"); !ok || v != "Dockerfile.local" {
		t.Errorf("Lookup(DOCKERFILE) = %q, %v", v, ok)
	}
	if v, ok := e.Lookup("STEND_VERSION"); !ok || v != "1.4.0" {
		t.Errorf("Lookup(STEND_VERSION) = %q, %v; the process environment wins", v, ok)
	}
	if _, ok := e.Lookup("NOPE"); ok {
		t.Error("Lookup(NOPE) found a value")
	}
	if s, err := expand("${DB_PASS}@${MISSING:-x}", e.Lookup); err != nil || s != "from env@x" {
		t.Errorf("expand = %q, %v", s, err)
	}

	// the env files alone, a later file over an earlier one
	wantVars := map[string]string{
		"DB_PASS": "from env", "DOCKERFILE": "Dockerfile.local",
		"STEND_VERSION": "1.0.0", "EXCHANGE": "orders",
		"UPSTREAM": "payments.internal", "COVER_DIR": "/app/covdata",
		"LOCAL_ENV": "ignored", "TESTS_DIR": "from-file",
	}
	vars := e.FileVars()
	if !reflect.DeepEqual(vars, wantVars) {
		t.Errorf("FileVars:\n got %v\nwant %v", vars, wantVars)
	}
	vars["DB_PASS"] = "changed"
	if v, _ := e.Lookup("DB_PASS"); v != "from env" {
		t.Errorf("FileVars returned the env's own map: Lookup = %q", v)
	}
}

func TestManifestExpand_GitSource(t *testing.T) {
	m, _, err := expandProject(t, map[string]string{
		".stend/stend.yaml": "project: orders-api\napp: { service: app, port: 8080 }\n" +
			"source: { git: \"https://${GIT_HOST}/shop/orders-api.git\" }\n",
	}, map[string]string{"GIT_HOST": "git.example.org"})
	if err != nil {
		t.Fatalf("Expand: %v", err)
	}
	if want := "https://git.example.org/shop/orders-api.git"; m.Source.Git != want {
		t.Errorf("source.git = %q, want %q", m.Source.Git, want)
	}
}

func TestManifestExpand_Errors(t *testing.T) {
	const head = "project: orders-api\napp: { service: app, port: 8080 }\n"
	tests := []struct {
		name  string
		files map[string]string
		env   map[string]string
		want  []string
	}{
		{
			name: "unset variables, each with its file and key",
			files: map[string]string{
				".stend/stend.yaml": head +
					"stend:\n  postgres: { DB_PASS: \"${DB_PASS}\" }\n" +
					"vars: { host: \"${APP_HOST}\" }\n",
				".stend/local.yaml": "\ncoverage: { dir: \"${COVER_DIR}\" }\n",
			},
			want: []string{
				".stend/stend.yaml:4: stend.postgres.DB_PASS: ${DB_PASS} is not set",
				".stend/stend.yaml:5: vars.host: ${APP_HOST} is not set",
				".stend/local.yaml:2: coverage.dir: ${COVER_DIR} is not set",
			},
		},
		{
			name: "a relative coverage dir, once expanded",
			files: map[string]string{
				".stend/stend.yaml": head + "coverage:\n  dir: ${COVER_DIR:-covdata}\n",
			},
			want: []string{`.stend/stend.yaml:4: coverage.dir: "covdata": want an absolute path`},
		},
		{
			name: "a report that holds the project",
			files: map[string]string{
				".stend/stend.yaml": head + "report: ..\n",
			},
			want: []string{`.stend/stend.yaml:3: report: ".." holds the project`},
		},
		{
			name: "a report that is the project",
			files: map[string]string{
				".stend/stend.yaml": head + "report: .\n",
			},
			want: []string{`.stend/stend.yaml:3: report: "." holds the project`},
		},
		{
			name: "a report that is dir",
			files: map[string]string{
				".stend/stend.yaml": head + "dir: e2e\nreport: e2e/\n",
			},
			want: []string{`.stend/stend.yaml:4: report: "e2e/" holds dir, the tests`},
		},
		{
			name: "a report that holds the state of the stands, once expanded",
			files: map[string]string{
				".stend/stend.yaml": head + "report: ${REPORT:-.stend/state}\n",
			},
			want: []string{`.stend/stend.yaml:3: report: ".stend/state" holds ` +
				"the state of the stands"},
		},
		{
			name: "a bad variable",
			files: map[string]string{
				".stend/stend.yaml": head + "report: \"${REPORT\"\n",
			},
			want: []string{".stend/stend.yaml:3: report: ${REPORT: no closing }"},
		},
		{
			name: "a missing env file",
			files: map[string]string{
				".stend/stend.yaml": head + "env_files: [.env, .env.local]\n",
				".env":              "A=1\n",
			},
			want: []string{".stend/stend.yaml:3: env_files[1]: .env.local: no such file"},
		},
		{
			name: "env files expand from the process environment only",
			files: map[string]string{
				".stend/stend.yaml": head + "env_files: [.env, \"${EXTRA}\"]\n",
				".env":              "EXTRA=.env.extra\n",
			},
			want: []string{".stend/stend.yaml:3: env_files[1]: ${EXTRA} is not set"},
		},
		{
			name: "an error in an env file names the file and the line",
			files: map[string]string{
				".stend/stend.yaml": head + "env_files: [../shared.env]\n",
				"../shared.env":     "A=1\n\nB=\"open\n",
			},
			want: []string{"../shared.env:3: B: no closing \""},
		},
		{
			name: "env file from workspace.yaml",
			files: map[string]string{
				"../.stend/workspace.yaml": "env_files: [.env]\n",
				".stend/stend.yaml":        head,
			},
			want: []string{"../.stend/workspace.yaml:1: env_files[0]: .env: no such file"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := expandProject(t, tt.files, tt.env)
			if err == nil {
				t.Fatal("Expand succeeded")
			}
			lines := strings.Split(err.Error(), "\n")
			if len(lines) != len(tt.want) {
				t.Errorf("got %d errors, want %d:\n%v", len(lines), len(tt.want), err)
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error does not contain %q:\n%v", w, err)
				}
			}
		})
	}
}

func TestManifestExpand_NoEnvFiles(t *testing.T) {
	files := map[string]string{
		".stend/stend.yaml": "project: orders-api\napp: { service: app, port: 8080 }\n",
	}
	m, e, err := expandProject(t, files, map[string]string{"A": "1"})
	if err != nil {
		t.Fatalf("Expand: %v", err)
	}
	if v, _ := e.Lookup("A"); v != "1" {
		t.Errorf("Lookup(A) = %q", v)
	}
	if m.Dir != DefaultDir || len(m.Vars) != 0 {
		t.Errorf("dir = %q, vars = %v", m.Dir, m.Vars)
	}
}
