// Package golden compares the HTTP answers of a handler with golden files, for
// the tests that keep the answers of the sidecar's API unchanged: its clients,
// the test suites of the projects, assert on them.
//
// A golden file is testdata/golden/<name>.txt of the package under test: the
// status line, the Content-Type and Allow headers when the answer has them, an
// empty line and the body as it was sent. go test -update writes the files
// again.
package golden

import (
	"bytes"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/assanoff/skit/rest/router"
)

var update = flag.Bool("update", false, "write the golden files of the tests")

// Case is a request whose answer is compared with the golden file Name.
type Case struct {
	// Name is the golden file without its extension: testdata/golden/Name.txt.
	Name   string
	Method string
	Target string
	// ContentType is the Content-Type of the request; empty sends none.
	ContentType string
	Body        string
}

// Routes returns the routes a module installs on the skit router the sidecar
// serves them with, so a request that matches none of them, or matches a path
// with another method, is answered as the sidecar answers it.
func Routes(install func(handle func(string, http.Handler))) http.Handler {
	r := router.New()
	install(func(pattern string, h http.Handler) { r.Handle(pattern, h) })
	return r
}

// Answers serves each case with h and compares its answer with its golden file.
func Answers(t *testing.T, h http.Handler, cases []Case) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			Check(t, c.Name, Serve(t, h, c))
		})
	}
}

// Serve serves the request of c with h and returns the answer as a golden file
// holds it.
func Serve(t *testing.T, h http.Handler, c Case) []byte {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), c.Method, c.Target,
		strings.NewReader(c.Body))
	if c.ContentType != "" {
		r.Header.Set("Content-Type", c.ContentType)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return Format(w.Result().StatusCode, w.Result().Header, w.Body.Bytes())
}

// Format writes an answer as a golden file holds it.
func Format(status int, header http.Header, body []byte) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "HTTP %d %s\n", status, http.StatusText(status))
	for _, key := range []string{"Content-Type", "Allow"} {
		if v := header.Values(key); len(v) > 0 {
			fmt.Fprintf(&b, "%s: %s\n", key, strings.Join(v, ", "))
		}
	}
	b.WriteString("\n")
	b.Write(body)
	return b.Bytes()
}

// Check compares got with testdata/golden/<name>.txt, or writes the file with
// -update.
func Check(t *testing.T, name string, got []byte) {
	t.Helper()
	file := filepath.Join("testdata", "golden", name+".txt")
	if *update {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("%v (go test -update writes it)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs (go test -update writes it):\n--- got\n%s\n--- want\n%s",
			file, got, want)
	}
}
