package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/assanoff/skit/rest"

	"github.com/assanoff/stend/internal/core"
)

// execTimeout is how long to wait for a command: a service's CronJob task in an
// empty test environment takes seconds.
const execTimeout = 2 * time.Minute

// Plugin runs commands in the test environment's containers.
type Plugin struct {
	socket  string
	project string
	client  *Client
}

// New creates a plugin that uses the Docker socket at socket for the compose
// project project.
func New(socket, project string) *Plugin {
	return &Plugin{
		socket:  socket,
		project: project,
	}
}

// Name returns the plugin name
func (p *Plugin) Name() string {
	return "docker"
}

// DisplayName returns the display name
func (p *Plugin) DisplayName() string {
	return "Docker"
}

// Description returns the plugin description
func (p *Plugin) Description() string {
	return "Run commands in the containers of the compose project"
}

// Icon returns the plugin icon
func (p *Plugin) Icon() string {
	return "🐳"
}

// Initialize checks that the Docker socket is mounted and creates the client.
func (p *Plugin) Initialize(_ core.PluginConfig) error {
	if _, err := os.Stat(p.socket); err != nil {
		return fmt.Errorf("docker socket %s: %w", p.socket, err)
	}
	p.client = NewClient(p.socket, p.project)
	slog.Info("Docker plugin initialized", "project", p.project)
	return nil
}

// Install registers the routes.
func (p *Plugin) Install(handle func(pattern string, h http.Handler)) {
	handle("POST /api/docker/exec", http.HandlerFunc(p.execHandler))
}

// HasUI returns true if the plugin has a UI
func (p *Plugin) HasUI() bool {
	return false
}

// UIPath returns the UI path
func (p *Plugin) UIPath() string {
	return ""
}

// HealthCheck checks the plugin's state
func (p *Plugin) HealthCheck() error {
	if p.client == nil {
		return errors.New("docker client not initialized")
	}
	return nil
}

// Close is a no-op: the plugin holds nothing open.
func (p *Plugin) Close() error {
	return nil
}

type execRequest struct {
	Service string   `json:"service"`
	Cmd     []string `json:"cmd"`
}

// execHandler runs a command in the service's container. 200 means the command
// ran (with any exit code), 404 means the project has no such service.
func (p *Plugin) execHandler(w http.ResponseWriter, r *http.Request) {
	var req execRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, r, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Service) == "" || len(req.Cmd) == 0 {
		respondError(w, r, http.StatusBadRequest, "service and cmd must be provided")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), execTimeout)
	defer cancel()
	res, err := p.client.Exec(ctx, req.Service, req.Cmd)
	if errors.Is(err, ErrNoService) {
		respondError(w, r, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		slog.Error("Docker exec failed", "service", req.Service, "error", err)
		respondError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	slog.Info("Docker exec", "service", req.Service, "cmd", req.Cmd, "exit_code", res.ExitCode)
	_ = rest.Respond(r.Context(), w, rest.JSON(res))
}

func respondError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": msg}, status))
}
