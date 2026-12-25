package cli

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/environ"
)

// TestRemigrate: the command does the remigrate reset of stend suite, once,
// on both stands.
func TestRemigrate(t *testing.T) {
	stdout := map[string]string{
		"manifest": "stend-orders-api: the database is remigrated\n",
	}
	for _, bed := range testbeds {
		t.Run(bed.name, func(t *testing.T) {
			ev := newEvents(t)
			root := t.TempDir()
			tb := bed.new(t, root, ev, newSidecar(t, ev, http.StatusOK))
			tb.open(t, "")
			if err := (&remigrateCommand{}).run(t.Context(),
				tb.tg); err != nil {
				t.Fatal(err)
			}
			want := []string{"remigrate"}
			if got := ev.list(t, tb.tg.root); !slices.Equal(got, want) {
				t.Errorf("events %q, want %q", got, want)
			}
			if tb.out.String() != stdout[bed.name] {
				t.Errorf("stdout %q, want %q", tb.out, stdout[bed.name])
			}
		})
	}
}

func TestRemigrate_Errors(t *testing.T) {
	tests := []struct {
		name     string
		manifest string
		copy     string
		code     int // of the step
		want     string
	}{
		{name: "the step fails", manifest: standManifest, code: 3,
			want: ".stend/stend.yaml:5: reset.remigrate[0]: orders-api " +
				"migrate reset in app: exit status 3"},
		{name: "no steps", manifest: minimal,
			want: ".stend/stend.yaml: reset.remigrate: not set: set the " +
				"commands that recreate the database"},
		{name: "not up", manifest: standManifest, copy: "b",
			want: "the stand stend-orders-api_b is not up: stend up " +
				"--name b starts it"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := newEvents(t)
			root := t.TempDir()
			writeProject(t, root,
				map[string]string{".stend/stend.yaml": tt.manifest})
			tb := manifestBed(t, root, ev, newSidecar(t, ev, http.StatusOK))
			tb.d.exec = func(string, []string, environ.Stdio) int {
				return tt.code
			}
			tb.open(t, tt.copy)
			err := (&remigrateCommand{Name: tt.copy}).run(t.Context(), tb.tg)
			if err == nil || err.Error() != tt.want {
				t.Fatalf("err = %v, want %s", err, tt.want)
			}
			if tb.out.Len() != 0 {
				t.Errorf("stdout %q", tb.out)
			}
		})
	}
}

// sourceDocker is docker for a project whose compose files need STEND_SOURCE:
// a compose command with the files fails without it, as compose does; by the
// project name alone there are no containers.
const sourceDocker = `#!/bin/sh
case " $* " in
*" --file "*)
	if [ -z "$STEND_SOURCE" ]; then
		echo "required variable STEND_SOURCE is missing a value" >&2
		exit 1
	fi ;;
esac
`

// TestExecute_NoSource: the commands that address a stand do not need the
// sources of the application. In a project whose sources are not known on
// this machine and whose stand is not up, down has nothing to remove and
// the others say that the stand is not up, not what compose misses.
func TestExecute_NoSource(t *testing.T) {
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/stend.yaml": standManifest +
			"source: { git: \"https://git.example.org/orders-api.git\" }\n" +
			"compose: { files: [docker-compose.yml] }\n",
		"docker-compose.yml": "services:\n  app:\n    build: " +
			"${STEND_SOURCE:?STEND_SOURCE is missing}\n",
	})
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"),
		[]byte(sourceDocker), 0o755); err != nil {
		t.Fatal(err)
	}
	path := "PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")
	const notUp = "the stand stend-orders-api is not up: stend up starts it"
	tests := []struct {
		args           []string
		code           int
		stdout, stderr string
	}{
		{args: []string{"down"},
			stdout: "no stand stend-orders-api here: nothing to remove\n"},
		{args: []string{"down", "-v"},
			stdout: "no stand stend-orders-api here: nothing to remove\n"},
		{args: []string{"ps"}, stdout: "no stand of orders-api is up\n"},
		{args: []string{"logs"}, code: 1, stderr: notUp},
		{args: []string{"exec", "app", "true"}, code: 1, stderr: notUp},
		{args: []string{"restart"}, code: 1, stderr: notUp},
		{args: []string{"remigrate"}, code: 1, stderr: notUp},
		{args: []string{"open"}, code: 1, stderr: notUp},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			r := runStend(t, root, []string{path}, tt.args...)
			// a test binary with coverage adds a warning to stderr
			if r.code != tt.code || r.stdout != tt.stdout ||
				!strings.Contains(r.stderr, tt.stderr) ||
				strings.Contains(r.stderr, environ.SourceVar) {
				t.Errorf("exit %d, stdout %q, stderr %q; want %d, %q, %q",
					r.code, r.stdout, r.stderr, tt.code, tt.stdout,
					tt.stderr)
			}
		})
	}
}
