package hurl

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	hurlcore "github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/plugins/hurl/templates"
	"github.com/assanoff/stend/internal/projectfile"
)

// configList serves the service config management fragment (GET
// /api/hurl/config?service=): service-level .env files + tests/<suite>/vars.env.
// It is swapped into #hurl-main (like fileView), so configs are edited in place.
func (m *module) configList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	svc, err := m.resolveService(r)
	if err != nil {
		alertError(w, err.Error())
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
			alertError(w, err.Error())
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
func (m *module) configFileSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service string `json:"service"`
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		alertError(w, "malformed JSON")
		return
	}
	dir, err := m.serviceDir(req.Service)
	if err != nil {
		alertError(w, err.Error())
		return
	}
	path, err := m.resolveConfigPath(dir, req.Name)
	if err != nil {
		alertError(w, err.Error())
		return
	}
	if err := writeConfigFile(path, req.Content); err != nil {
		alertError(w, err.Error())
		return
	}
	_, _ = fmt.Fprintf(w, `<div class="alert alert-success alert-transient">✓ saved: %s</div>`, html.EscapeString(req.Name))
}

// configFiles collects the service's editable configs: service-level .env files
// (sorted by name) + every suite's vars.env (even missing ones, which saving
// creates).
func (m *module) configFiles(svc *hurlcore.Service) []templates.ConfigFile {
	var out []templates.ConfigFile

	entries, _ := os.ReadDir(svc.Dir) // sorted by name
	for _, e := range entries {
		if !e.IsDir() && isEnvFileName(e.Name()) {
			out = append(out, readConfigFile(svc.Dir, e.Name(), e.Name()))
		}
	}

	if svc.Collection != nil {
		for _, s := range svc.Collection.Suites {
			rel := filepath.Join("tests", s.Name, "vars.env")
			out = append(out, readConfigFile(svc.Dir, rel, "vars.env · "+s.Name))
		}
	}
	return out
}

// readConfigFile reads a file's content and permissions. A file that is not there
// is empty; one that cannot be read has the error, and no content to save.
func readConfigFile(serviceDir, rel, label string) templates.ConfigFile {
	cf := templates.ConfigFile{Name: label, RelPath: rel, Mode: "new"}
	abs := filepath.Join(serviceDir, rel)
	fi, err := os.Stat(abs)
	if errors.Is(err, fs.ErrNotExist) {
		cf.Missing = true
		return cf
	}
	if err != nil {
		cf.Mode, cf.Error = "unreadable", err.Error()
		return cf
	}
	cf.Mode = fi.Mode().String()
	b, err := os.ReadFile(abs)
	if err != nil {
		cf.Error = err.Error()
	}
	cf.Content = string(b)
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
func (m *module) resolveConfigPath(serviceDir, name string) (string, error) {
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

// writeConfigFile writes a config. It is written in place where a file cannot be
// replaced: in a directory that takes no new files, and at a mount point, as a
// single file (.env.project) that is mounted into a container.
func writeConfigFile(path, content string) error {
	err := projectfile.Write(path, []byte(content))
	if errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS) ||
		errors.Is(err, syscall.EBUSY) {
		return os.WriteFile(path, []byte(content), 0o644)
	}
	return err
}
