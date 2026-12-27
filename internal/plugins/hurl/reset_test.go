package hurl

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// callLog is the service and the stend of a run in one server: it lists the
// truncates of the querier and the requests of the tests in their order.
type callLog struct {
	*httptest.Server
	mu    sync.Mutex
	calls []string
}

// newCallLog starts a callLog whose querier answers with status.
func newCallLog(t *testing.T, status int) *callLog {
	t.Helper()
	l := &callLog{}
	l.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := r.URL.Path
		if call == "/api/querier" {
			var q struct {
				Operation string   `json:"operation"`
				Tables    []string `json:"tables"`
				Restart   bool     `json:"restart_identity"`
			}
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				t.Errorf("querier: %v", err)
			}
			call = fmt.Sprintf("%s %s restart=%t", q.Operation, strings.Join(q.Tables, ","), q.Restart)
			w.WriteHeader(status)
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		l.calls = append(l.calls, call)
	}))
	t.Cleanup(l.Close)
	return l
}

// newResetProject makes a project of suites, each the text of its suite.conf
// ("" for none) and with the files a and b, which request /<suite>/a and
// /<suite>/b of base with the variable locale, "-" without a matrix.
func newResetProject(t *testing.T, base string, suites map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, conf := range suites {
		files := map[string]string{"vars.env": "app=" + base + "\nlocale=-\n"}
		for _, f := range []string{"a", "b"} {
			files[f+".hurl"] = "GET {{app}}/" + name + "/" + f + "/{{locale}}\nHTTP 200\n"
		}
		if conf != "" {
			files["suite.conf"] = conf
		}
		dir := filepath.Join(root, "tests", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for f, body := range files {
			if err := os.WriteFile(filepath.Join(dir, f), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return root
}

// runEvents runs the query of GET /api/hurl/events and returns its messages.
func runEvents(t *testing.T, m *module, query string) []string {
	t.Helper()
	rec := httptest.NewRecorder()
	m.events(rec, httptest.NewRequest("GET", "/api/hurl/events?"+query, nil))
	return messages(t, rec.Body.String())
}

// TestRunResets: a run from the UI applies the resets of suite.conf as `stend
// suite` does, and says which; a file gets the before of its suite. A run on the
// current data, a step and plain HTTP have none.
func TestRunResets(t *testing.T) {
	if _, err := exec.LookPath("hurl"); err != nil {
		t.Skip("no hurl binary")
	}
	const orders = "truncate orders restart=true"
	suites := map[string]string{
		"1.both":    "before = truncate-restart:orders\nbetween = truncate:orders,items\n",
		"2.before":  "before = truncate-restart:orders\n",
		"3.between": "before = none\nbetween = truncate-restart:orders\n",
		"4.matrix":  "before = truncate-restart:orders\n[matrix]\nlocale = en, de\n",
		"5.file":    "before = truncate-restart:orders\nbetween = remigrate\n",
		"6.seed":    "before = truncate-restart:orders\nseed = catalog\n",
	}
	tests := []struct {
		name  string
		query string // {tests} is the tests directory
		calls []string
		log   []string // of the resets
	}{
		{
			name:  "before and between",
			query: "suite=1.both",
			calls: []string{orders, "/1.both/a/-", "truncate orders,items restart=false", "/1.both/b/-"},
			log:   []string{"reset before: truncate-restart:orders", "reset between: truncate:orders,items"},
		},
		{
			name:  "before only",
			query: "suite=2.before",
			calls: []string{orders, "/2.before/a/-", "/2.before/b/-"},
			log:   []string{"reset before: truncate-restart:orders"},
		},
		{
			name:  "between only",
			query: "suite=3.between",
			calls: []string{"/3.between/a/-", orders, "/3.between/b/-"},
			log:   []string{"reset before: none", "reset between: truncate-restart:orders"},
		},
		{
			name:  "every variant of a matrix",
			query: "suite=4.matrix",
			calls: []string{orders, "/4.matrix/a/en", "/4.matrix/b/en", orders, "/4.matrix/a/de", "/4.matrix/b/de"},
			log:   []string{"reset before: truncate-restart:orders", "reset before: truncate-restart:orders"},
		},
		{
			name:  "a file has the before of its suite",
			query: "file={tests}/1.both/b.hurl",
			calls: []string{orders, "/1.both/b/-"},
			log:   []string{"reset before: truncate-restart:orders"},
		},
		{
			name:  "a file needs no between",
			query: "file={tests}/5.file/b.hurl",
			calls: []string{orders, "/5.file/b/-"},
			log:   []string{"reset before: truncate-restart:orders"},
		},
		{
			name:  "a suite on the current data",
			query: "suite=1.both&reset=none",
			calls: []string{"/1.both/a/-", "/1.both/b/-"},
			log:   []string{"on the current data: no resets"},
		},
		{
			name:  "a suite with a seed on the current data",
			query: "suite=6.seed&reset=none",
			calls: []string{"/6.seed/a/-", "/6.seed/b/-"},
			log:   []string{"on the current data: no resets"},
		},
		{
			name:  "plain HTTP",
			query: "suite=6.seed&mode=http",
			calls: []string{"/6.seed/a/-", "/6.seed/b/-"},
			log:   []string{"on the current data: no resets"},
		},
		{
			name:  "a step",
			query: "file={tests}/1.both/a.hurl&index=0",
			calls: []string{"/1.both/a/-"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stend := newCallLog(t, http.StatusOK)
			root := newResetProject(t, stend.URL, suites)
			query := strings.ReplaceAll(tt.query, "{tests}", url.QueryEscape(filepath.Join(root, "tests")))

			msgs := runEvents(t, newModule(root, stend.URL), query)

			if !slices.Equal(stend.calls, tt.calls) {
				t.Errorf("calls = %q\nwant    %q", stend.calls, tt.calls)
			}
			var log []string
			for _, msg := range msgs {
				line := strings.TrimSuffix(strings.TrimPrefix(msg, "<div>"), "</div>")
				if strings.HasPrefix(line, "reset ") || strings.HasPrefix(line, "on the current") {
					log = append(log, line)
				}
			}
			if !slices.Equal(log, tt.log) {
				t.Errorf("log of the resets = %q\nwant %q", log, tt.log)
			}
			if s := part(msgs, "summary"); !strings.Contains(s, "failed=0") {
				t.Errorf("summary = %q, want no failure", s)
			}
		})
	}
}

// TestRunAllResets: a run of all suites resets for each of them, and runs each
// once for every variant of its matrix; the navigation counts them all.
func TestRunAllResets(t *testing.T) {
	if _, err := exec.LookPath("hurl"); err != nil {
		t.Skip("no hurl binary")
	}
	stend := newCallLog(t, http.StatusOK)
	m := newModule(newResetProject(t, stend.URL, map[string]string{
		"1.a": "before = truncate:orders\n",
		"2.b": "before = none\nbetween = truncate:items\n",
		"3.c": "before = truncate:orders\nenv = mode\n[matrix]\nlocale = en, de\nmode = x, y\n",
	}), stend.URL)
	ch, _, cancel := m.live.subscribe(m.navServices())
	defer cancel()

	msgs := runEvents(t, m, "suite=all")

	want := []string{"truncate orders restart=false", "/1.a/a/-", "/1.a/b/-",
		"/2.b/a/-", "truncate items restart=false", "/2.b/b/-",
		"truncate orders restart=false", "/3.c/a/en", "/3.c/b/en",
		"truncate orders restart=false", "/3.c/a/de", "/3.c/b/de"}
	if !slices.Equal(stend.calls, want) {
		t.Errorf("calls = %q\nwant    %q", stend.calls, want)
	}
	assertHas(t, "log", strings.Join(msgs, "\n"), "3.c: the app-env matrix (mode)",
		"3.c: matrix, 2 variant(s)", "variant: locale=de")
	assertHas(t, "summary", part(msgs, "summary"), "passed=8 failed=0")
	live := drain(ch)
	if len(live) == 0 {
		t.Fatal("the navigation got no messages")
	}
	assertHas(t, "navigation", status(t, live[len(live)-1], filepath.Base(m.workspaceRoot)), "8/8")
}

// TestRunNeedsMoreThanTheQuerier: a run whose resets the UI cannot apply does
// not start: it says what is missing and which command has it, and offers a run
// on the current data. The report of the last run stays.
func TestRunNeedsMoreThanTheQuerier(t *testing.T) {
	const after = ", which the UI cannot apply. Run it with: "
	suites := map[string]string{
		"1.default": "",
		"2.between": "before = none\nbetween = remigrate\n",
		"3.seed":    "before = truncate:orders\nseed = catalog, orders\n",
		"4.both":    "seed = catalog\n",
		"5.ok":      "before = none\n",
	}
	tests := []struct {
		query string // {tests} is the tests directory
		want  string
	}{
		{"suite=1.default", "1.default needs remigrate" + after + "stend suite --only 1.default (--name N"},
		{"suite=2.between", "2.between needs remigrate" + after + "stend suite --only 2.between (--name N"},
		{"suite=3.seed", "3.seed needs the seed catalog, orders" + after + "stend suite --only 3.seed (--name N"},
		{"suite=4.both", "4.both needs remigrate and the seed catalog" + after + "stend suite --only 4.both (--name N"},
		{"file={tests}/3.seed/a.hurl", "3.seed needs the seed catalog, orders" + after + "stend suite --only 3.seed (--name N"},
		{"suite=all", "1.default needs remigrate; 2.between needs remigrate; 3.seed needs the seed catalog, orders; " +
			"4.both needs remigrate and the seed catalog" + after + "stend suite (--name N"},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			stend := newCallLog(t, http.StatusOK)
			root := newResetProject(t, stend.URL, suites)
			query := strings.ReplaceAll(tt.query, "{tests}", url.QueryEscape(filepath.Join(root, "tests")))
			m := newModule(root, stend.URL)
			report := filepath.Join(m.reportDir(), "index.html")
			if err := os.MkdirAll(m.reportDir(), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(report, []byte("last run"), 0o600); err != nil {
				t.Fatal(err)
			}

			msgs := runEvents(t, m, query)

			assertHas(t, "log", msgs[0], "alert-warning", "did not start: "+tt.want)
			assertHas(t, "done", part(msgs, "done"), `hx-get="/api/hurl/run?`, "reset=none",
				`hx-target="closest [data-run]"`, "Run on the current data")
			if len(stend.calls) != 0 {
				t.Errorf("calls = %q, want none", stend.calls)
			}
			if _, err := os.Stat(report); err != nil {
				t.Errorf("the report of the last run is gone: %v", err)
			}
		})
	}
}

// TestRunStopsOnFailedReset: no file runs after a reset that failed, the run
// failed, and the navigation shows it aborted, none of its files queued.
func TestRunStopsOnFailedReset(t *testing.T) {
	stend := newCallLog(t, http.StatusBadGateway)
	root := newResetProject(t, stend.URL, map[string]string{"1.a": "before = truncate:orders\n"})
	m := newModule(root, stend.URL)
	ch, _, cancel := m.live.subscribe(m.navServices())
	defer cancel()

	msgs := runEvents(t, m, "suite=1.a")

	if want := []string{"truncate orders restart=false"}; !slices.Equal(stend.calls, want) {
		t.Errorf("calls = %q, want %q", stend.calls, want)
	}
	assertHas(t, "log", strings.Join(msgs, "\n"), "error: truncate [orders]: querier 502", "the run stops")
	assertHas(t, "summary", part(msgs, "summary"), "passed=0 failed=1")
	live := drain(ch)
	if len(live) == 0 {
		t.Fatal("the navigation got no messages")
	}
	assertHas(t, "navigation", status(t, live[len(live)-1], filepath.Base(root)), "aborted")
	if st := m.live.files; len(st) != 0 {
		t.Errorf("files of the navigation = %v, want none queued", st)
	}
}

// TestCurrentDataControls: every place that starts a run offers it on the
// current data too, the run view passes the choice on, and the panel of a suite
// says beforehand what the UI cannot apply.
func TestCurrentDataControls(t *testing.T) {
	root := newResetProject(t, "", map[string]string{
		"1.seed": "before = none\nseed = catalog\n",
		"2.ok":   "before = none\n",
	})
	m := newModule(root, "")
	service := filepath.Base(root)
	get := func(h http.HandlerFunc, target string) string {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest("GET", target, nil))
		return rec.Body.String()
	}
	const note = "needs the seed catalog, which the UI cannot apply. Run it with: stend suite --only 1.seed"

	page := get(m.treePage, "/api/hurl?suite=1.seed&file=a.hurl")
	file := url.QueryEscape(filepath.Join(root, "tests", "1.seed", "a.hurl"))
	assertHas(t, "page", page, note,
		`hx-get="/api/hurl/run?suite=all&amp;service=`+service+`&amp;reset=none"`,
		`hx-get="/api/hurl/run?service=`+service+`&amp;suite=1.seed&amp;reset=none"`,
		`hx-get="/api/hurl/run?service=`+service+`&amp;file=`+file+`&amp;reset=none"`)
	if panel := get(m.suiteView, "/api/hurl/suite?suite=2.ok"); strings.Contains(panel, "cannot apply") {
		t.Errorf("panel = %s\na suite without resets has a note", panel)
	}
	assertHas(t, "run view", get(m.runFragment, "/api/hurl/run?suite=1.seed&reset=none"),
		`hx-get="/api/hurl/events?service=&amp;suite=1.seed&amp;reset=none"`, "data-run")
}
