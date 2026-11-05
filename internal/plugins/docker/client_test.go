package docker

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/core"
)

// fakeDocker is a Docker Engine API on a unix socket: a single container app of
// the project stand, whose exec writes stdout and stderr and exits with exitCode.
type fakeDocker struct {
	exitCode int
	stdout   string
	stderr   string
	// filters is the filter of the last container list, cmd is the exec command.
	filters string
	cmd     []string
}

func (f *fakeDocker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/containers/json":
		f.filters = r.URL.Query().Get("filters")
		containers := []map[string]string{}
		if strings.Contains(f.filters, "com.docker.compose.project=stand") &&
			strings.Contains(f.filters, "com.docker.compose.service=app") {
			containers = append(containers, map[string]string{"Id": "c1"})
		}
		_ = json.NewEncoder(w).Encode(containers)
	case r.Method == http.MethodPost && r.URL.Path == "/containers/c1/exec":
		var body struct {
			Cmd          []string
			AttachStdout bool
			AttachStderr bool
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.cmd = body.Cmd
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"Id": "e1"})
	case r.Method == http.MethodPost && r.URL.Path == "/exec/e1/start":
		w.Header().Set("Content-Type", "application/vnd.docker.multiplexed-stream")
		_, _ = w.Write(frame(1, f.stdout))
		_, _ = w.Write(frame(2, f.stderr))
	case r.Method == http.MethodGet && r.URL.Path == "/exec/e1/json":
		_ = json.NewEncoder(w).Encode(map[string]any{"Running": false, "ExitCode": f.exitCode})
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
	}
}

// frame builds a frame of Docker's multiplexed stream.
func frame(stream byte, data string) []byte {
	header := make([]byte, 8)
	header[0] = stream
	binary.BigEndian.PutUint32(header[4:], uint32(len(data)))
	return append(header, data...)
}

// serve starts fake on a unix socket and returns the socket path. The directory
// is short: on macOS a socket path is at most 104 bytes.
func serve(t *testing.T, fake http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "dk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(fake)
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
	return socket
}

// The command runs in the container of a service of its own project: the output
// is split by stream, and a non-zero exit code is in the result, not an error.
func TestExec(t *testing.T) {
	tests := []struct {
		name     string
		exitCode int
		stdout   string
		stderr   string
	}{
		{
			name:   "success",
			stdout: "done\n",
			stderr: "{\"msg\":\"cleanup finished\"}\n",
		},
		{
			name:     "failure",
			exitCode: 1,
			stderr:   "{\"msg\":\"cleanup failed\"}\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeDocker{
				exitCode: tt.exitCode,
				stdout:   tt.stdout,
				stderr:   tt.stderr,
			}
			c := NewClient(serve(t, fake), "stand")

			got, err := c.Exec(t.Context(), "app", []string{"/usr/bin/orders-api", "cleanup"})

			if err != nil {
				t.Fatalf("Exec() error = %v", err)
			}
			want := Result{
				ExitCode: tt.exitCode,
				Stdout:   tt.stdout,
				Stderr:   tt.stderr,
			}
			if got != want {
				t.Errorf("Exec() = %+v, want %+v", got, want)
			}
			if strings.Join(fake.cmd, " ") != "/usr/bin/orders-api cleanup" {
				t.Errorf("cmd = %q, want the command as is", fake.cmd)
			}
		})
	}
}

// The service is looked up only among the containers of its own project: it is
// not visible from another project.
func TestExecOtherProject(t *testing.T) {
	fake := &fakeDocker{}
	c := NewClient(serve(t, fake), "other")

	_, err := c.Exec(t.Context(), "app", []string{"true"})

	if !errors.Is(err, ErrNoService) {
		t.Errorf("Exec() error = %v, want ErrNoService", err)
	}
	if !strings.Contains(fake.filters, "com.docker.compose.project=other") {
		t.Errorf("filters = %s, want the label of the project", fake.filters)
	}
}

// The handler responds with the command's outcome, 404 for a service outside
// its project and 400 for a request without a service or command.
func TestExecHandler(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantStatus int
		wantBody   string
	}{
		{
			name:       "command",
			body:       `{"service": "app", "cmd": ["/usr/bin/orders-api", "cleanup"]}`,
			wantStatus: http.StatusOK,
			wantBody:   `"exit_code":0`,
		},
		{
			name:       "no such service",
			body:       `{"service": "db", "cmd": ["true"]}`,
			wantStatus: http.StatusNotFound,
			wantBody:   "no running container",
		},
		{
			name:       "no command",
			body:       `{"service": "app"}`,
			wantStatus: http.StatusBadRequest,
			wantBody:   "service and cmd",
		},
		{
			name:       "not JSON",
			body:       `service=app`,
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid JSON",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := New(serve(t, &fakeDocker{}), "stand")
			if err := p.Initialize(core.PluginConfig{}); err != nil {
				t.Fatalf("Initialize() error = %v", err)
			}
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/docker/exec", bytes.NewBufferString(tt.body))

			p.execHandler(rec, req)

			if rec.Code != tt.wantStatus || !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Errorf("response = %d %s, want %d with %q", rec.Code, rec.Body.String(), tt.wantStatus, tt.wantBody)
			}
		})
	}
}

// Without a mounted socket the plugin does not initialize.
func TestInitializeWithoutSocket(t *testing.T) {
	p := New(filepath.Join(t.TempDir(), "missing.sock"), "stand")

	if err := p.Initialize(core.PluginConfig{}); err == nil {
		t.Error("Initialize() error = nil, want an error")
	}
}
