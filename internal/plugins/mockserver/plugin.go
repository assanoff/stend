// Package mockserver is the mock server plugin: the admin API and UI under
// /api/mockserver, and the mock engine on its own port, which answers HTTP
// requests and gRPC calls.
package mockserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/assanoff/stend/internal/core"
	"github.com/assanoff/stend/internal/grpctypes"
	"github.com/assanoff/stend/internal/mock"
	"github.com/assanoff/stend/internal/mock/archive"
	"github.com/assanoff/stend/internal/mock/engine"
)

// Plugin is the mock server plugin.
type Plugin struct {
	store      *mock.Store
	archive    *archive.Archive
	engine     *http.Server
	admin      *admin
	ui         *ui
	sourceFile string
	stopAfter  time.Duration
	loaded     loadStatus

	// ephemeral holds the IDs of stubs added through the JSON namespace
	// (/api/mockserver/api/mocks): fixtures for a single test run. They are
	// kept out of the source file, which every UI edit rewrites from the
	// whole session.
	ephemeralMu sync.Mutex
	ephemeral   map[string]bool

	// inFile has the file forms (formOf) of the mocks that the session fileOf
	// had when it was last loaded from the source file or written to it. Another
	// mock in the file was written there by somebody else since. Another current
	// session, after a reset too, is without the mocks of the file.
	fileMu sync.Mutex
	inFile map[string]bool
	fileOf string
}

// loadStatus reports how loading the initial mock file went.
type loadStatus struct {
	Message string
	Success bool
}

// New creates the plugin.
func New() *Plugin {
	return &Plugin{}
}

func (p *Plugin) Name() string        { return "mockserver" }
func (p *Plugin) DisplayName() string { return "Mock Server" }
func (p *Plugin) HasUI() bool         { return true }
func (p *Plugin) UIPath() string      { return "/plugins/mockserver" }
func (p *Plugin) Icon() string        { return "🎭" }

func (p *Plugin) Description() string {
	return "HTTP and gRPC mock server with dynamic mocks and request history"
}

// configInt reads an integer setting (JSON numbers arrive as float64).
func configInt(cfg map[string]any, key string, fallback int) int {
	switch v := cfg[key].(type) {
	case int:
		return v
	case float64:
		return int(v)
	}
	return fallback
}

// Initialize reads the settings, restores the archived sessions, loads the
// initial mock file and starts the mock engine. Settings: mock_port
// (8080), history_retention (0: unlimited), persistence_directory
// (STEND_MOCKS_DIR, then "sessions"), initial_mocks_file
// (STEND_INITIAL_MOCKS) and shutdown_timeout_sec (5).
func (p *Plugin) Initialize(config core.PluginConfig) error {
	cfg := config.Config
	port := configInt(cfg, "mock_port", 8080)
	dir, _ := cfg["persistence_directory"].(string)
	if dir == "" {
		dir = os.Getenv("STEND_MOCKS_DIR")
	}
	if dir == "" {
		dir = "sessions"
	}
	p.sourceFile, _ = cfg["initial_mocks_file"].(string)
	if p.sourceFile == "" {
		p.sourceFile = os.Getenv("STEND_INITIAL_MOCKS")
	}
	p.stopAfter = time.Duration(configInt(cfg, "shutdown_timeout_sec", 5)) * time.Second

	sessions, err := archive.Load(dir)
	if err != nil {
		slog.Warn("Unable to load sessions", "error", err)
	}
	p.archive = archive.New(dir)
	p.store = mock.NewStore(sessions, configInt(cfg, "history_retention", 0), p.archive)
	p.admin = &admin{store: p.store}
	p.ui = &ui{store: p.store, status: p.loadStatus, sourceFile: p.sourceFile,
		sync: p.syncSourceFile}
	p.loaded = p.loadInitialMocks()

	// Descriptor sets of the gRPC upstreams lie beside the mocks file.
	types := "mocks"
	if p.sourceFile != "" {
		types = filepath.Dir(p.sourceFile)
	}
	protocols := &http.Protocols{}
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true) // for gRPC calls
	p.engine = &http.Server{
		Addr:              ":" + strconv.Itoa(port),
		Handler:           engine.NewWithCalls(p.store, grpctypes.FromDir(types)),
		Protocols:         protocols,
		ReadHeaderTimeout: 30 * time.Second,
	}
	go func() {
		slog.Info("Starting mock server", "port", port)
		err := p.engine.ListenAndServe()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("Mock server failed", "error", err)
		}
	}()
	slog.Info("MockServer plugin initialized successfully")
	return nil
}

func (p *Plugin) loadStatus() loadStatus {
	return p.loaded
}

// loadInitialMocks adds the stubs of the initial mock file to the current
// session, unless the session already has stubs (restored from the
// archive).
func (p *Plugin) loadInitialMocks() loadStatus {
	if p.sourceFile == "" {
		return loadStatus{Message: "Initial mocks file is not configured"}
	}
	defer p.noteLoaded()
	path := filepath.Clean(p.sourceFile)
	data, err := os.ReadFile(path)
	if err != nil {
		slog.Warn("Failed to read initial mocks file", "file", path, "error", err)
		return loadStatus{Message: fmt.Sprintf("Failed to read initial mocks (%s)", err)}
	}
	var stubs []*mock.Stub
	if err := yaml.Unmarshal(data, &stubs); err != nil {
		slog.Warn("Failed to parse initial mocks file", "file", path, "error", err)
		return loadStatus{Message: fmt.Sprintf("Failed to parse initial mocks (%s)", err)}
	}
	if len(stubs) == 0 {
		slog.Info("Initial mocks file is empty", "file", path)
		return loadStatus{Message: fmt.Sprintf("Initial mocks file %s is empty", path)}
	}
	current := p.store.Current()
	if n := len(current.Mocks); n > 0 {
		slog.Info("Skipping initial mocks load: session already has mocks",
			"file", path, "existing_mocks", n)
		return loadStatus{
			Message: fmt.Sprintf("Initial mocks skipped: session already has %d mocks", n),
			Success: true,
		}
	}
	loaded := 0
	for _, st := range stubs {
		if st == nil {
			continue
		}
		if err := st.Prepare(); err != nil {
			slog.Warn("Skipping invalid mock from initial file", "error", err)
			continue
		}
		if _, err := p.store.Add(current.ID, st); err != nil {
			slog.Warn("Failed to add mock from initial file", "error", err)
			continue
		}
		loaded++
	}
	if loaded == 0 {
		slog.Warn("Initial mocks file had no valid entries", "file", path)
		return loadStatus{Message: "Initial mocks file had no valid entries"}
	}
	slog.Info("Initial mocks loaded", "file", path, "count", loaded)
	return loadStatus{Message: fmt.Sprintf("Initial mocks loaded: %d", loaded), Success: true}
}

// Install registers the admin API and the UI. Every route exists in the
// UI namespace (/api/mockserver) and the JSON namespace
// (/api/mockserver/api), with two differences:
//
//   - stub changes made in the UI namespace are written back to the
//     source file; those made in the JSON namespace are not. Its clients
//     are tests registering a stub for one run: stored in the file, such
//     a stub would come back armed again (its used-up quota is runtime
//     state) and break the next run;
//   - GET mocks and GET history are pages in the UI namespace and JSON
//     only in the JSON namespace.
func (p *Plugin) Install(register func(pattern string, h http.Handler)) {
	const base = "/api/mockserver"
	const api = base + "/api"
	a, u := p.admin, p.ui

	// Pages and htmx fragments.
	register("GET "+base, serve(u.index))
	register("GET "+base+"/history", serve(u.historyPage))
	register("GET "+base+"/mocks", serve(u.mocksPage))
	register("GET "+base+"/visualize", serve(u.visualizePage))
	register("GET "+base+"/fragments/history-list", serve(u.historyList))
	register("GET "+base+"/fragments/history-detail", serve(u.historyDetail))
	register("GET "+base+"/fragments/mocks-list", serve(u.mocksList))
	register("GET "+base+"/fragments/mock-editor", serve(u.mockEditor))
	register("GET "+base+"/fragments/sessions-list", serve(u.sessionsList))
	register("GET "+base+"/fragments/session-summary", serve(u.sessionSummary))
	register("GET "+base+"/fragments/session-verify", serve(u.verifySummary))
	register("POST "+base+"/fragments/session-verify", serve(u.verifySummary))
	register("GET "+base+"/fragments/import-modal", serve(u.importModal))
	register("POST "+base+"/fragments/import", serve(u.importSessions))
	register("GET "+base+"/fragments/visualization", serve(u.visualization))
	register("GET "+base+"/fragments/initial-status", serve(u.initialStatus))
	register("GET "+base+"/fragments/mocks-source", serve(u.mocksSource))
	register("POST "+base+"/mocks/source", serve(p.loading(u.saveSource)))
	register("POST "+base+"/mocks/reload", serve(p.loading(u.reloadSource)))
	// The mock editor and the card lock buttons (HTML in, HTML out; the
	// changes are synced to the source file, see ui_mocks.go).
	register("POST "+base+"/fragments/mock", serve(p.checked(u.createMock)))
	register("PUT "+base+"/fragments/mock/{id}", serve(p.checked(u.updateMock)))
	register("POST "+base+"/fragments/mock/{id}/lock", serve(u.lockMock(true)))
	register("POST "+base+"/fragments/mock/{id}/unlock", serve(u.lockMock(false)))

	// Stub changes: synced to the source file in the UI namespace only.
	register("POST "+base+"/mocks", serve(p.checked(p.synced(dropIDs(a.addMocks)))))
	register("POST "+base+"/mocks/lock", serve(p.synced(a.lockMocks)))
	register("POST "+base+"/mocks/unlock", serve(p.synced(a.unlockMocks)))
	register("PUT "+base+"/mocks/{id}", serve(p.checked(p.synced(a.updateMock))))
	register("DELETE "+base+"/mocks/{id}", serve(p.checked(p.synced(a.deleteMock))))
	register("GET "+api+"/mocks", serve(a.listMocks))
	register("POST "+api+"/mocks", serve(p.ephemeralAdd(a.addMocks)))
	register("POST "+api+"/mocks/lock", serve(a.lockMocks))
	register("POST "+api+"/mocks/unlock", serve(a.unlockMocks))
	register("PUT "+api+"/mocks/{id}", serve(a.updateMock))
	register("DELETE "+api+"/mocks/{id}", serve(a.deleteMock))
	register("GET "+api+"/history", serve(a.history))

	// Routes shared by both namespaces.
	for _, ns := range []string{base, api} {
		register("GET "+ns+"/history/summary", serve(a.historyFlow))
		register("GET "+ns+"/history/export", serve(a.exportHistory))
		register("GET "+ns+"/sessions", serve(a.sessions))
		register("POST "+ns+"/sessions", serve(a.newSession))
		register("PUT "+ns+"/sessions", serve(a.renameSession))
		register("POST "+ns+"/sessions/verify", serve(a.verify))
		register("GET "+ns+"/sessions/summary", serve(a.summaries))
		register("POST "+ns+"/sessions/import", serve(a.importSessions))
		register("GET "+ns+"/sessions/export", serve(a.exportSessions))
		register("POST "+ns+"/reset", serve(a.reset))
	}
}

// adding is an endpoint that reports the IDs of the stubs it added.
type adding func(http.ResponseWriter, *http.Request) ([]string, error)

func dropIDs(fn adding) endpoint {
	return func(w http.ResponseWriter, r *http.Request) error {
		_, err := fn(w, r)
		return err
	}
}

// ephemeralAdd remembers the stubs added by fn as ephemeral.
func (p *Plugin) ephemeralAdd(fn adding) endpoint {
	return func(w http.ResponseWriter, r *http.Request) error {
		ids, err := fn(w, r)
		if err == nil {
			p.ephemeralMu.Lock()
			if p.ephemeral == nil {
				p.ephemeral = map[string]bool{}
			}
			for _, id := range ids {
				p.ephemeral[id] = true
			}
			p.ephemeralMu.Unlock()
		}
		return err
	}
}

// synced writes the session back to the source file after fn succeeds.
// A reset is never synced: it would empty the file. Mocks added with a reset
// replace those of the file.
func (p *Plugin) synced(fn endpoint) endpoint {
	return func(w http.ResponseWriter, r *http.Request) error {
		err := fn(w, r)
		if err == nil {
			if queryBool(r, "reset") {
				p.fileMu.Lock()
				p.fileOf = p.store.CurrentID()
				p.fileMu.Unlock()
			}
			p.syncSourceFile()
		}
		return err
	}
}

// checked refuses a change of the mocks with 409 before fn makes it when the
// source file cannot be written back (see notLoaded): the author of the change
// would take it for saved.
func (p *Plugin) checked(fn endpoint) endpoint {
	return func(w http.ResponseWriter, r *http.Request) error {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return fail(http.StatusBadRequest, "failed to read payload")
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next, _ := readStubs(r) // what is wrong with them is for fn to say
		for _, st := range next {
			_ = st.Prepare()
		}
		r.Body = io.NopCloser(bytes.NewReader(body))

		if err = p.writable(r, next); err == nil {
			return fn(w, r)
		}
		err = fmt.Errorf("the change is not made: %w", err)
		if r.Header.Get("HX-Request") != "true" {
			return fail(http.StatusConflict, err.Error())
		}
		if r.Method == http.MethodDelete { // a card has no place for a message
			w.Header().Set("HX-Retarget", "#mocks-file-status")
			w.Header().Set("HX-Reswap", "innerHTML")
		}
		return editorFailure(w, http.StatusConflict, err)
	}
}

// writable is notLoaded for a request that adds next, before it is done. A
// session that it opens gets only the locked mocks of the current one.
func (p *Plugin) writable(r *http.Request, next []*mock.Stub) error {
	q := r.URL.Query()
	opens := r.PathValue("id") == "" && q.Get("session")+q.Get("newSession") != ""
	reset := queryBool(r, "reset")

	p.fileMu.Lock()
	defer p.fileMu.Unlock()
	current := p.store.Current()
	has := p.withoutEphemeral(current.Mocks)
	if opens {
		has = slices.DeleteFunc(has, func(st *mock.Stub) bool {
			return st.Meta == nil || !st.Meta.Locked
		})
	}
	err := p.notLoaded(slices.Concat(next, has), !opens && (reset || current.ID == p.fileOf))
	if err == nil && !opens && !reset && current.ID != p.fileOf {
		// The session has the mocks of the file again: the request may
		// change or delete them.
		p.inFile, p.fileOf = formsOf(has), current.ID
	}
	return err
}

// loading notes what fn has loaded from the source file.
func (p *Plugin) loading(fn endpoint) endpoint {
	return func(w http.ResponseWriter, r *http.Request) error {
		defer p.noteLoaded()
		return fn(w, r)
	}
}

// noteLoaded notes that the source file has the mocks of the session.
func (p *Plugin) noteLoaded() {
	p.fileMu.Lock()
	defer p.fileMu.Unlock()
	current := p.store.Current()
	p.inFile, p.fileOf = formsOf(current.Mocks), current.ID
}

// notLoaded reports what the source file holds that stend has not loaded, so
// that a write would erase it: a part that does not load, or a mock that is
// neither among stubs nor, with loaded, in inFile. A file that cannot be opened
// is not an error here: nor can it be written. It needs fileMu.
func (p *Plugin) notLoaded(stubs []*mock.Stub, loaded bool) error {
	text, err := readSourceText(p.sourceFile)
	if err != nil {
		return nil
	}
	doc, held, err := parseSource(text)
	if err == nil {
		known := formsOf(stubs)
		if loaded {
			maps.Copy(known, p.inFile)
		}
		i := slices.IndexFunc(held, func(st *mock.Stub) bool {
			return !known[formOf(st)]
		})
		if i < 0 {
			return nil
		}
		err = fmt.Errorf("line %d: a mock that is not in the session",
			doc.Content[0].Content[i].Line)
	}
	return fmt.Errorf("a write to %s would erase what is not loaded from it: "+
		"%w; load the file, corrected if it has an error: Reload from file in "+
		"the UI, or stend mocks load --reset with this file",
		filepath.Base(p.sourceFile), err)
}

// withoutEphemeral filters the ephemeral stubs out of the stubs written to
// the source file. Since they are never in the file, this only keeps them
// from being appended. IDs no longer in the session (after a reset, a
// reload or a restart) are forgotten on the way.
func (p *Plugin) withoutEphemeral(stubs []*mock.Stub) []*mock.Stub {
	p.ephemeralMu.Lock()
	defer p.ephemeralMu.Unlock()
	if len(p.ephemeral) == 0 {
		return stubs
	}
	alive := map[string]bool{}
	kept := make([]*mock.Stub, 0, len(stubs))
	for _, st := range stubs {
		if st != nil && st.Meta != nil && p.ephemeral[st.Meta.ID] {
			alive[st.Meta.ID] = true
			continue
		}
		kept = append(kept, st)
	}
	p.ephemeral = alive
	return kept
}

// syncSourceFile writes the current session back to the source file. A
// failure is logged: the change itself has been applied.
func (p *Plugin) syncSourceFile() {
	if p.sourceFile == "" || p.store == nil {
		return
	}
	p.fileMu.Lock()
	defer p.fileMu.Unlock()
	current := p.store.Current()
	stubs := p.withoutEphemeral(current.Mocks)
	err := p.notLoaded(stubs, current.ID == p.fileOf)
	if err == nil {
		err = syncSource(p.sourceFile, stubs)
	}
	if err != nil {
		slog.Error("Failed to sync mocks to source file", "file", p.sourceFile, "error", err)
		return
	}
	p.inFile, p.fileOf = formsOf(stubs), current.ID
}

// HealthCheck reports whether the plugin is initialized.
func (p *Plugin) HealthCheck() error {
	if p.store == nil {
		return errors.New("mock services not initialized")
	}
	return nil
}

// Close stops the mock engine and writes the pending session snapshots.
func (p *Plugin) Close() error {
	var errs []error
	if p.engine != nil {
		slog.Info("Shutting down mock server")
		ctx, cancel := context.WithTimeout(context.Background(), p.stopAfter)
		defer cancel()
		errs = append(errs, p.engine.Shutdown(ctx))
	}
	if p.archive != nil {
		errs = append(errs, p.archive.Close())
	}
	return errors.Join(errs...)
}
