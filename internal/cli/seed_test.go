package cli

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/environ"
)

// seedManifest is standManifest with the command that loads the seeds.
const seedManifest = standManifest + "  seed: { service: db, run: load }\n"

// loading is the event of that command, which is followed by its stdin.
const loading = "exec db sh -e -c load"

func seedCmd(name string, seeds ...string) *seedCommand {
	c := &seedCommand{Name: name}
	c.Args.Seeds = seeds
	return c
}

// seedBed returns the open testbed of a project with yaml, the seeds a and b
// and tests; the command that loads a seed adds its stdin to ev, and fails
// for one that holds "bad".
func seedBed(t *testing.T, ev *events, yaml string,
	tests map[string]string) *testbed {
	t.Helper()
	root := t.TempDir()
	writeProject(t, root, map[string]string{
		".stend/stend.yaml": yaml,
		"seeds/a.sql":       "sql of a",
		"seeds/b.sql":       "sql of b",
		"seeds/broken.sql":  "bad sql",
	})
	writeTests(t, root, tests)
	tb := manifestBed(t, root, ev, newSidecar(t, ev, http.StatusOK))
	tb.d.exec = func(service string, _ []string, s environ.Stdio) int {
		if service != "db" {
			return 0
		}
		sql, err := io.ReadAll(s.Stdin)
		if err != nil {
			t.Error(err)
		}
		ev.add(string(sql))
		if strings.Contains(string(sql), "bad") {
			_, _ = io.WriteString(s.Stderr, "ERROR: syntax\n")
			return 3
		}
		_, _ = io.WriteString(s.Stderr, "NOTICE: "+string(sql)+"\n")
		return 0
	}
	tb.open(t, "")
	return tb
}

// TestSuite_Seed: the seeds follow every reset, before and between, in their
// order, and no reset means no seed; every matrix variant and --only get
// them too.
func TestSuite_Seed(t *testing.T) {
	const conf = "before = truncate:t\nseed = b, a\n"
	seeds := []string{loading, "sql of b", loading, "sql of a"}
	fileA, fileB := "hurl tests/01.s/01.a.hurl", "hurl tests/01.s/02.b.hurl"
	reset := append([]string{"truncate t"}, seeds...)
	tests := []struct {
		name, conf string
		only       []string
		want       []string
	}{
		{name: "before", conf: conf,
			want: slices.Concat(reset, []string{fileA, fileB})},
		{name: "between", conf: conf + "between = remigrate\n",
			want: slices.Concat(reset, []string{fileA, "remigrate"}, seeds,
				[]string{fileB})},
		{name: "matrix", conf: conf + "[matrix]\nk = 1, 2\n",
			want: slices.Concat(reset, []string{fileA + " k=1", fileB + " k=1"},
				reset, []string{fileA + " k=2", fileB + " k=2"})},
		{name: "only", conf: conf, only: []string{"01.s/02.b.hurl"},
			want: slices.Concat(reset, []string{fileB})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := newEvents(t)
			tb := seedBed(t, ev, seedManifest, map[string]string{
				"01.s/01.a.hurl": "", "01.s/02.b.hurl": "",
				"01.s/suite.conf": tt.conf})
			c := &suiteCommand{Only: tt.only}
			if err := c.run(t.Context(), tb.tg); err != nil {
				t.Fatal(err)
			}
			if got := ev.list(t, tb.tg.root); !slices.Equal(got, tt.want) {
				t.Errorf("events %q, want %q", got, tt.want)
			}
			if want := "[INFO] seed: b in db\nNOTICE: sql of b\n"; !strings.
				Contains(tb.err.String(), want) {
				t.Errorf("stderr has no %q:\n%s", want, tb.err)
			}
		})
	}
}

// TestSuite_SeedFails: a seed that fails stops the run before its files.
func TestSuite_SeedFails(t *testing.T) {
	ev := newEvents(t)
	tb := seedBed(t, ev, seedManifest, map[string]string{
		"01.s/01.a.hurl":  "",
		"01.s/suite.conf": "before = truncate:t\nseed = broken, a\n"})
	err := (&suiteCommand{}).run(t.Context(), tb.tg)
	want := `reset before="truncate:t" (01.s): seed broken: ` +
		".stend/stend.yaml:6: reset.seed.run: load in db: exit status 3: " +
		"ERROR: syntax"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %s", err, want)
	}
	events := []string{"truncate t", loading, "bad sql"}
	if got := ev.list(t, tb.tg.root); !slices.Equal(got, events) {
		t.Errorf("events %q, want %q", got, events)
	}
}

// seedProblems are suites whose seed cannot be loaded, and why.
var seedProblems = []struct{ name, yaml, conf, want string }{
	{"before none", seedManifest, "before = none\nseed = a, b\n",
		"01.s: seed with before = none in suite.conf: a second run would " +
			"load it over the data of the first; set before to " +
			"truncate:<tables> or remigrate"},
	{"no reset.seed", standManifest, "seed = a\n",
		"01.s: .stend/stend.yaml: reset.seed: not set: set the " +
			"command that loads SQL from its stdin, as { service: postgres, " +
			"run: psql -v ON_ERROR_STOP=1 -U <user> -d <database> }"},
	{"no file", seedManifest, "seed = c, a, d\n",
		"01.s: no file seeds/c.sql: add it\n01.s: no file seeds/d.sql: add it"},
}

// TestSeed_Problems: stend suite and stend test end before they record a run
// or touch the stand.
func TestSeed_Problems(t *testing.T) {
	commands := map[string]func(context.Context, *testbed) error{
		"suite": func(ctx context.Context, tb *testbed) error {
			return (&suiteCommand{}).run(ctx, tb.tg)
		},
		"test": func(ctx context.Context, tb *testbed) error {
			return (&testCommand{}).run(ctx, tb.s)
		},
	}
	for _, tt := range seedProblems {
		tests := map[string]string{"01.s/01.a.hurl": "",
			"01.s/suite.conf": tt.conf}
		for name, run := range commands {
			t.Run(tt.name+"/"+name, func(t *testing.T) {
				tb := seedBed(t, newEvents(t), tt.yaml, tests)
				home := bedHome(t, tb)
				err := run(t.Context(), tb)
				if err == nil || err.Error() != tt.want {
					t.Errorf("err = %v, want %s", err, tt.want)
				}
				if len(tb.d.calls) != 0 || len(runs(t, home)) != 0 {
					t.Errorf("calls %q, want none and no run", tb.d.calls)
				}
			})
		}
	}
}

// TestSeed_AttachedRun: a run of the agent, which is recorded before stend
// suite starts, ends on such a suite without touching the stand.
func TestSeed_AttachedRun(t *testing.T) {
	tb := seedBed(t, newEvents(t), seedManifest, map[string]string{
		"01.s/01.a.hurl": "", "01.s/suite.conf": "seed = c\n"})
	bedHome(t, tb)
	rec, err := startRecord(t.Context(), tb.tg)
	if err != nil {
		t.Fatal(err)
	}
	err = (&suiteCommand{}).recorded(t.Context(), tb.tg, rec)
	const want = "01.s: no file seeds/c.sql: add it"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %s", err, want)
	}
	if len(tb.d.calls) != 0 {
		t.Errorf("calls %q, want none", tb.d.calls)
	}
}

// TestSeed_NoManifest: without a manifest a seed is an error, of stend suite
// before it records a run, and of stend seed.
func TestSeed_NoManifest(t *testing.T) {
	const want = ": seeds need .stend/stend.yaml with reset.seed: stend " +
		"init writes the file"
	srv, path := fakeStend(t)
	root, home := t.TempDir(), t.TempDir()
	writeTests(t, root, map[string]string{"01.s/01.a.hurl": "",
		"01.s/suite.conf": "seed = a\n"})
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"suite", "--url", srv.URL}, "01.s" + want},
		{[]string{"seed", "a"}, "stend seed" + want},
	} {
		r := runStend(t, root, []string{path, "STEND_HOME=" + home},
			tt.args...)
		if r.code != 1 || r.stdout != "" ||
			!strings.HasPrefix(r.stderr, tt.want+"\n") {
			t.Errorf("%q: exit %d, stdout %q, stderr %q, want 1 and %s",
				tt.args, r.code, r.stdout, r.stderr, tt.want)
		}
	}
	if got := runs(t, home); len(got) != 0 {
		t.Errorf("runs %+v, want none", got)
	}
}

// TestSeed: stend seed loads the seeds it names in their order, without a
// reset; one that is not there is an error before any is loaded.
func TestSeed(t *testing.T) {
	tests := []struct {
		name   string
		seeds  []string
		events []string
		err    string
	}{
		{name: "two", seeds: []string{"b", "a"},
			events: []string{loading, "sql of b", loading, "sql of a"}},
		{name: "no file", seeds: []string{"a", "c"},
			err: "stend seed: no file seeds/c.sql: add it"},
		{name: "fails", seeds: []string{"broken", "a"},
			events: []string{loading, "bad sql"},
			err: "seed broken: .stend/stend.yaml:6: reset.seed.run: load in " +
				"db: exit status 3: ERROR: syntax"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := newEvents(t)
			tb := seedBed(t, ev, seedManifest, nil)
			err := seedCmd("", tt.seeds...).run(t.Context(), tb.tg)
			stdout := ""
			if tt.err == "" {
				stdout = "stend-orders-api: loaded b, a\n"
			}
			if (err == nil) != (tt.err == "") ||
				err != nil && err.Error() != tt.err {
				t.Errorf("err = %v, want %q", err, tt.err)
			}
			if got := ev.list(t, tb.tg.root); !slices.Equal(got, tt.events) {
				t.Errorf("events %q, want %q", got, tt.events)
			}
			if tb.out.String() != stdout {
				t.Errorf("stdout %q, want %q", tb.out, stdout)
			}
		})
	}
}
