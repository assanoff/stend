package hurl

import (
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeReport writes index.html with body into dir, modified at mod.
func writeReport(t *testing.T, dir, body string, mod time.Time) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "index.html")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mod, mod); err != nil {
		t.Fatal(err)
	}
}

// getReport returns the body of GET /api/hurl/report/.
func getReport(t *testing.T, m *Module) string {
	t.Helper()
	rec := httptest.NewRecorder()
	m.reportFiles().ServeHTTP(rec, httptest.NewRequest("GET", "/api/hurl/report/", nil))
	body, err := io.ReadAll(rec.Result().Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// TestReportFilesServesLatestRun: /api/hurl/report/ serves the latest run, from the
// UI (report/) or from the host (host-report/, `make suite`, mounted read-only),
// and the run of the UI when the host report is not mounted.
func TestReportFilesServesLatestRun(t *testing.T) {
	root := t.TempDir()
	m := &Module{workspaceRoot: root}
	now := time.Now()

	writeReport(t, filepath.Join(root, "report"), "ui run", now.Add(-time.Hour))
	if got := getReport(t, m); got != "ui run" {
		t.Errorf("no host report: got %q, want the run of the UI", got)
	}

	writeReport(t, filepath.Join(root, "host-report"), "host run", now)
	if got := getReport(t, m); got != "host run" {
		t.Errorf("host run is newer: got %q, want it", got)
	}

	writeReport(t, filepath.Join(root, "report"), "ui run again", now.Add(time.Hour))
	if got := getReport(t, m); got != "ui run again" {
		t.Errorf("UI run is newer: got %q, want it", got)
	}
}
