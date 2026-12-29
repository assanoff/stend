package hurl

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The form of a description names the service as it is, so what the form sends
// is saved for a service with any name.
func TestDocFormNamesService(t *testing.T) {
	field := regexp.MustCompile(`<input type="hidden" name="(\w+)" value="([^"]*)"/>`)
	for _, service := range []string{"orders", "my app", "заказы", `a&b "c"+d`} {
		t.Run(service, func(t *testing.T) {
			root := t.TempDir()
			newProject(t, filepath.Join(root, "other"))
			newProject(t, filepath.Join(root, service))
			mux := http.NewServeMux()
			New(root, "").Install(func(p string, h http.Handler) { mux.Handle(p, h) })
			serve := func(method, target, body string) string {
				t.Helper()
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequest(method, target, strings.NewReader(body)))
				return w.Body.String()
			}

			page := serve(http.MethodGet, "/api/hurl/doc?suite=01.s&service="+url.QueryEscape(service), "")
			form := map[string]string{"content": "# About"}
			for _, m := range field.FindAllStringSubmatch(page, -1) {
				form[m[1]] = html.UnescapeString(m[2])
			}
			body, err := json.Marshal(form)
			if err != nil {
				t.Fatal(err)
			}
			answer := serve(http.MethodPost, "/api/hurl/doc", string(body))

			path := filepath.Join(root, service, "tests", "01.s", "doc.md")
			if got, err := os.ReadFile(path); err != nil || string(got) != "# About" {
				t.Errorf("doc.md is %q, %v; the form %v was answered\n%s", got, err, form, answer)
			}
		})
	}
}
