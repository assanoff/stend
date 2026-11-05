package hurl

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	hurlcore "github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/plugins/hurl/templates"
)

// configList serves the service config management fragment (GET
// /api/hurl/config?service=): service-level .env files + tests/<suite>/vars.env.
// It is swapped into #hurl-main (like fileView), so configs are edited in place.
func (m *Module) configList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.resolveService(r)
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	q := r.URL.Query()
	var files []templates.ConfigFile
	switch {
	case q.Get("file") != "":
		// ?file=<name>: one specific service config (e.g. .env.project, the gear
		// button at bundle level). Shown even if missing (it gets created).
		name := q.Get("file")
		if _, err := m.resolveConfigPath(svc.Dir, name); err != nil {
			fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
			return
		}
		files = []templates.ConfigFile{readConfigFile(svc.Dir, name, name)}
	case q.Get("suite") != "":
		// ?suite=<name>: only this suite's vars.env (the gear on the suite row).
		want := filepath.Join("tests", q.Get("suite"), "vars.env")
		for _, f := range m.configFiles(svc) {
			if f.RelPath == want {
				files = append(files, f)
			}
		}
	default:
		// all service configs (the gear on the service row).
		files = m.configFiles(svc)
	}
	_ = templates.ConfigPane(templates.ConfigView{Service: svc.Name, Files: files}).Render(r.Context(), w)
}

// configFileSave writes a config (POST /api/hurl/config/file, JSON {service, name,
// content}), keeping the permissions of an existing file. Returns an alert fragment.
func (m *Module) configFileSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service string `json:"service"`
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fmt.Fprint(w, `<div class="alert alert-error">malformed JSON</div>`)
		return
	}
	dir, err := m.serviceDir(req.Service)
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	path, err := m.resolveConfigPath(dir, req.Name)
	if err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	if err := writeConfigFile(path, req.Content); err != nil {
		fmt.Fprintf(w, `<div class="alert alert-error">%s</div>`, html.EscapeString(err.Error()))
		return
	}
	fmt.Fprintf(w, `<div class="alert alert-success alert-transient">✓ saved: %s</div>`, html.EscapeString(req.Name))
}

// configFiles collects the service's editable configs: service-level .env files
// (sorted by name) + every suite's vars.env (even missing ones, which saving
// creates).
func (m *Module) configFiles(svc *hurlcore.Service) []templates.ConfigFile {
	var out []templates.ConfigFile

	entries, _ := os.ReadDir(svc.Dir)
	var names []string
	for _, e := range entries {
		if !e.IsDir() && isEnvFileName(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, n := range names {
		out = append(out, readConfigFile(svc.Dir, n, n))
	}

	if svc.Collection != nil {
		for _, s := range svc.Collection.Suites {
			rel := filepath.Join("tests", s.Name, "vars.env")
			out = append(out, readConfigFile(svc.Dir, rel, "vars.env · "+s.Name))
		}
	}
	return out
}

// readConfigFile reads a file's content and permissions (empty if it doesn't exist).
func readConfigFile(serviceDir, rel, label string) templates.ConfigFile {
	cf := templates.ConfigFile{Name: label, RelPath: rel, Mode: "new"}
	abs := filepath.Join(serviceDir, rel)
	if fi, err := os.Stat(abs); err == nil {
		cf.Mode = fi.Mode().String()
		if b, err := os.ReadFile(abs); err == nil {
			cf.Content = string(b)
		}
	} else {
		cf.Missing = true
	}
	return cf
}

// isEnvFileName reports a service-level config: `.env`, `.env.*` or `*.env`
// (e.g. .env, .env.project, .env.example, postgres.env).
func isEnvFileName(n string) bool {
	return n == ".env" || strings.HasPrefix(n, ".env") || strings.HasSuffix(n, ".env")
}

// resolveConfigPath validates relpath and returns the absolute path within the
// service. Only an env file directly in the service dir or tests/<suite>/vars.env
// is allowed. Blocks path traversal and editing arbitrary files.
func (m *Module) resolveConfigPath(serviceDir, name string) (string, error) {
	clean := filepath.Clean(name)
	if clean == "." || clean == "" || filepath.IsAbs(clean) || strings.Contains(clean, "..") {
		return "", fmt.Errorf("invalid path: %s", name)
	}
	sep := string(filepath.Separator)
	if strings.HasPrefix(clean, "tests"+sep) {
		parts := strings.Split(clean, sep)
		if len(parts) == 3 && parts[2] == "vars.env" && suiteNameRE.MatchString(parts[1]) {
			return filepath.Join(serviceDir, clean), nil
		}
		return "", fmt.Errorf("invalid path: %s", name)
	}
	if strings.ContainsRune(clean, filepath.Separator) || !isEnvFileName(clean) {
		return "", fmt.Errorf("invalid config: %s", name)
	}
	return filepath.Join(serviceDir, clean), nil
}

// writeConfigFile writes a config atomically, keeping the permissions of an
// existing file (new ones get 0644). This matters for .env (usually 0600): the
// CreateTemp file would otherwise narrow them, and overwriting must not change them.
func writeConfigFile(path, content string) error {
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cfg-*.tmp")
	if err != nil {
		// read-only directory: try writing in place.
		return os.WriteFile(path, []byte(content), mode)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		// a single-file bind mount (e.g. .env.project in a container): rename over
		// a mount point fails, so write in place with truncation. os.WriteFile
		// keeps an existing file's permissions (perm applies only on create).
		return os.WriteFile(path, []byte(content), mode)
	}
	return nil
}
