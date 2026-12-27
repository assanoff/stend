package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/assanoff/skit/rest"

	"github.com/assanoff/stend/internal/core"
)

// execTimeout is how long to wait for a command: a service's CronJob task in an
// empty test environment takes seconds.
const execTimeout = 2 * time.Minute

// controlTimeout is how long to wait for a log or for a stop or start: a stop
// waits for the service to shut down, 10 s by default.
const controlTimeout = time.Minute

// Plugin runs commands in, reads the logs of, stops and starts the test
// environment's containers.
type Plugin struct {
	socket  string
	project string
	client  *client
}

// New creates a plugin that uses the Docker socket at socket for the compose
// project project.
func New(socket, project string) *Plugin {
	return &Plugin{socket: socket, project: project}
}

// Name returns the plugin name, the one of its routes.
func (p *Plugin) Name() string { return "docker" }

// DisplayName returns the name shown to people.
func (p *Plugin) DisplayName() string { return "Docker" }

// Description returns the plugin description.
func (p *Plugin) Description() string {
	return "Commands, logs, stop and start for the containers of the compose project"
}

// Icon returns the plugin icon.
func (p *Plugin) Icon() string { return "🐳" }

// Initialize checks that the Docker socket is mounted and creates the client.
func (p *Plugin) Initialize(core.PluginConfig) error {
	if _, err := os.Stat(p.socket); err != nil {
		return fmt.Errorf("find docker socket: %w", err)
	}
	p.client = newClient(p.socket, p.project)
	slog.Info("Docker plugin initialized", "project", p.project)
	return nil
}

// Install registers the routes.
func (p *Plugin) Install(handle func(pattern string, h http.Handler)) {
	handle("POST /api/docker/exec", http.HandlerFunc(p.execHandler))
	handle("GET /api/docker/logs", http.HandlerFunc(p.logsHandler))
	handle("POST /api/docker/stop", http.HandlerFunc(p.stopHandler))
	handle("POST /api/docker/start", http.HandlerFunc(p.startHandler))
}

// HasUI reports whether the plugin has a UI.
func (p *Plugin) HasUI() bool { return false }

// UIPath returns the UI path.
func (p *Plugin) UIPath() string { return "" }

// HealthCheck is always fine: the plugin registers with a mounted socket only.
func (p *Plugin) HealthCheck() error { return nil }

// Close is a no-op: the plugin holds nothing open.
func (p *Plugin) Close() error { return nil }

type execRequest struct {
	Service string   `json:"service"`
	Cmd     []string `json:"cmd"`
}

// execHandler runs a command in the service's container. 200 means the command
// ran (with any exit code), 404 means the project has no such service and 409
// that it is not running.
func (p *Plugin) execHandler(w http.ResponseWriter, r *http.Request) {
	var req execRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		core.RespondError(w, r, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Service) == "" || len(req.Cmd) == 0 {
		core.RespondError(w, r, http.StatusBadRequest, "service and cmd must be provided")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), execTimeout)
	defer cancel()
	res, err := p.client.Exec(ctx, req.Service, req.Cmd)
	if err != nil {
		respondClientError(w, r, "Docker exec failed", req.Service, err)
		return
	}
	slog.Info("Docker exec", "service", req.Service, "cmd", req.Cmd, "exit_code", res.ExitCode)
	_ = rest.Respond(r.Context(), w, rest.JSON(res))
}

// logsHandler returns the log of the service's container as plain text.
func (p *Plugin) logsHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	service := strings.TrimSpace(query.Get("service"))
	if service == "" {
		core.RespondError(w, r, http.StatusBadRequest, "service must be provided")
		return
	}
	since, err := parseSince(query.Get("since"), time.Now())
	if err != nil {
		core.RespondError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	tail, err := parseTail(query.Get("tail"))
	if err != nil {
		core.RespondError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), controlTimeout)
	defer cancel()
	log, err := p.client.Logs(ctx, service, logsOptions{Since: since, Tail: tail})
	if err != nil {
		respondClientError(w, r, "Docker logs failed", service, err)
		return
	}
	_ = rest.Respond(r.Context(), w, text(log))
}

// stopHandler stops the service from the request body.
func (p *Plugin) stopHandler(w http.ResponseWriter, r *http.Request) {
	p.control(w, r, "stop", p.client.Stop)
}

// startHandler starts the service from the request body.
func (p *Plugin) startHandler(w http.ResponseWriter, r *http.Request) {
	p.control(w, r, "start", p.client.Start)
}

type controlRequest struct {
	Service string `json:"service"`
}

type controlResponse struct {
	Status     string `json:"status"`
	Containers int    `json:"containers"`
}

// controlFunc is the Stop or the Start of the client: it returns the number of
// the containers of service.
type controlFunc func(ctx context.Context, service string) (int, error)

// control applies action, the client's Stop or Start, to the service from the
// request body and responds with the number of its containers.
func (p *Plugin) control(w http.ResponseWriter, r *http.Request, name string, action controlFunc) {
	var req controlRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		core.RespondError(w, r, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Service) == "" {
		core.RespondError(w, r, http.StatusBadRequest, "service must be provided")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), controlTimeout)
	defer cancel()
	n, err := action(ctx, req.Service)
	if err != nil {
		respondClientError(w, r, "Docker "+name+" failed", req.Service, err)
		return
	}
	slog.Info("Docker "+name, "service", req.Service, "containers", n)
	_ = rest.Respond(r.Context(), w, rest.JSON(controlResponse{Status: "ok", Containers: n}))
}

// maxUnixTime is past the year 5000: a bigger number, NaN or Inf is a mistake.
const maxUnixTime = 1e11

// parseSince reads the since parameter of the logs the way `docker logs --since`
// does: an RFC 3339 time, a Unix time in seconds, or a duration back from now.
// Empty means the whole log.
func parseSince(s string, now time.Time) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	if sec, err := strconv.ParseFloat(s, 64); err == nil && sec >= 0 && sec < maxUnixTime {
		whole, frac := math.Modf(sec)
		return time.Unix(int64(whole), int64(math.Round(frac*1e9))), nil
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("since %q is not an RFC 3339 time, a Unix time or a duration", s)
}

// parseTail reads the tail parameter of the logs: a positive number of lines.
// Empty means the whole log.
func parseTail(s string) (int, error) {
	if s == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("tail %q is not a positive number of lines", s)
	}
	return n, nil
}

// respondClientError responds with the client's error: 404 when the project has
// no such service, 409 when the service is not running, 500 otherwise.
func respondClientError(w http.ResponseWriter, r *http.Request, msg, service string, err error) {
	switch {
	case errors.Is(err, errNoService):
		core.RespondError(w, r, http.StatusNotFound, err.Error())
	case errors.Is(err, errNotRunning):
		core.RespondError(w, r, http.StatusConflict, err.Error())
	default:
		slog.Error(msg, "service", service, "error", err)
		core.RespondError(w, r, http.StatusInternalServerError, err.Error())
	}
}

// text is a plain-text response body.
type text string

// Encode implements rest.ResponseEncoder.
func (t text) Encode() (body []byte, contentType string, err error) {
	return []byte(t), "text/plain; charset=utf-8", nil
}
