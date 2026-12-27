package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/core"
)

// fakeDocker is a Docker Engine API on a unix socket: a single container app of
// the project stand, whose exec writes stdout and stderr and exits with
// exitCode, and whose log is stdout followed by stderr.
type fakeDocker struct {
	exitCode int
	stdout   string
	stderr   string
	// state is the state of app: running when empty.
	state string
	// tty makes app a container with a TTY: its log is one raw stream.
	tty bool
	// filters is the filter of the last container list, cmd is the exec
	// command, logs is the query of the last log request, and actions are the
	// stop and start calls in order.
	filters string
	cmd     []string
	logs    url.Values
	actions []string
}

func (f *fakeDocker) running() bool {
	return f.state == "" || f.state == "running"
}

func (f *fakeDocker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/containers/json":
		f.filters = r.URL.Query().Get("filters")
		containers := []map[string]string{}
		// As in Docker, a stopped container is listed only with all=1.
		listed := f.running() || r.URL.Query().Get("all") == "1"
		if listed && strings.Contains(f.filters, "com.docker.compose.project=stand") &&
			strings.Contains(f.filters, "com.docker.compose.service=app") {
			state := "running"
			if !f.running() {
				state = f.state
			}
			containers = append(containers, map[string]string{"Id": "c1", "State": state})
		}
		_ = json.NewEncoder(w).Encode(containers)
	case r.Method == http.MethodGet && r.URL.Path == "/containers/c1/json":
		_ = json.NewEncoder(w).Encode(map[string]any{"Config": map[string]bool{"Tty": f.tty}})
	case r.Method == http.MethodGet && r.URL.Path == "/containers/c1/logs":
		f.logs = r.URL.Query()
		if f.tty {
			_, _ = io.WriteString(w, f.stdout+f.stderr)
			return
		}
		_, _ = w.Write(frame(1, f.stdout))
		_, _ = w.Write(frame(2, f.stderr))
	case r.Method == http.MethodPost && r.URL.Path == "/containers/c1/stop":
		f.actions = append(f.actions, "stop")
		if !f.running() {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		f.state = "exited"
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPost && r.URL.Path == "/containers/c1/start":
		f.actions = append(f.actions, "start")
		if f.running() {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		f.state = "running"
		w.WriteHeader(http.StatusNoContent)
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
// is short: on macOS a socket path is at most 104 bytes. NewTestServer refuses a
// listener of our own, hence NewUnstartedServer.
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

// newMux returns the plugin's routes on fake.
func newMux(t *testing.T, fake *fakeDocker) *http.ServeMux {
	t.Helper()
	p := New(serve(t, fake), "stand")
	if err := p.Initialize(core.PluginConfig{}); err != nil {
		t.Fatalf("Initialize() error = %v", err)
	}
	mux := http.NewServeMux()
	p.Install(mux.Handle)
	return mux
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
			c := newClient(serve(t, fake), "stand")

			got, err := c.Exec(t.Context(), "app", []string{"/usr/bin/orders-api", "cleanup"})

			if err != nil {
				t.Fatalf("Exec() error = %v", err)
			}
			want := execResult{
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

// The service is looked up only among the containers of its own project, and
// not among the one-off containers of `docker compose run`.
func TestExecOtherProject(t *testing.T) {
	fake := &fakeDocker{}
	c := newClient(serve(t, fake), "other")

	_, err := c.Exec(t.Context(), "app", []string{"true"})

	if !errors.Is(err, errNoService) {
		t.Errorf("Exec() error = %v, want ErrNoService", err)
	}
	if !strings.Contains(fake.filters, "com.docker.compose.project=other") ||
		!strings.Contains(fake.filters, "com.docker.compose.oneoff=False") {
		t.Errorf("filters = %s, want the label of the project and no one-off containers", fake.filters)
	}
}

// A command needs a running container: a stopped service is ErrNotRunning, not
// a missing one.
func TestExecNotRunning(t *testing.T) {
	c := newClient(serve(t, &fakeDocker{state: "exited"}), "stand")

	_, err := c.Exec(t.Context(), "app", []string{"true"})

	if !errors.Is(err, errNotRunning) {
		t.Errorf("Exec() error = %v, want ErrNotRunning", err)
	}
}

// The log merges stdout and stderr in order, with or without a TTY, and passes
// since and tail on to Docker; a stopped container still has its log.
func TestLogs(t *testing.T) {
	since := time.Date(2026, 1, 2, 15, 4, 5, 500_000_000, time.UTC)
	tests := []struct {
		name      string
		state     string
		tty       bool
		opts      logsOptions
		wantSince string
		wantTail  string
	}{
		{name: "multiplexed"},
		{name: "tty", tty: true},
		{name: "stopped", state: "exited"},
		{
			name:      "since and tail",
			opts:      logsOptions{Since: since, Tail: 5},
			wantSince: "1767366245.500000000",
			wantTail:  "5",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeDocker{
				stdout: "out\n",
				stderr: "err\n",
				state:  tt.state,
				tty:    tt.tty,
			}
			c := newClient(serve(t, fake), "stand")

			got, err := c.Logs(t.Context(), "app", tt.opts)

			if err != nil {
				t.Fatalf("Logs() error = %v", err)
			}
			if got != "out\nerr\n" {
				t.Errorf("Logs() = %q, want stdout and stderr in order", got)
			}
			q := fake.logs
			if q.Get("stdout") != "1" || q.Get("stderr") != "1" ||
				q.Get("since") != tt.wantSince || q.Get("tail") != tt.wantTail {
				t.Errorf("logs query = %v, want both streams, since %q and tail %q", q, tt.wantSince, tt.wantTail)
			}
		})
	}
}

// Stop and start change the state of the service's containers and do nothing
// to one already in that state: Docker's 304 for it is not an error.
func TestStopStart(t *testing.T) {
	fake := &fakeDocker{}
	c := newClient(serve(t, fake), "stand")
	steps := []struct {
		name      string
		action    func(context.Context, string) (int, error)
		wantState string
	}{
		{name: "stop", action: c.Stop, wantState: "exited"},
		{name: "stop again", action: c.Stop, wantState: "exited"},
		{name: "start", action: c.Start, wantState: "running"},
		{name: "start again", action: c.Start, wantState: "running"},
	}
	for _, s := range steps {
		n, err := s.action(t.Context(), "app")

		if err != nil || n != 1 {
			t.Fatalf("%s: (%d, %v), want 1 container", s.name, n, err)
		}
		if fake.state != s.wantState {
			t.Errorf("%s: state = %q, want %q", s.name, fake.state, s.wantState)
		}
	}
	if got := strings.Join(fake.actions, " "); got != "stop stop start start" {
		t.Errorf("actions = %q, want every call sent to Docker", got)
	}
}

// since is an RFC 3339 time, a Unix time or a duration back from now.
func TestParseSince(t *testing.T) {
	now := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	tests := []struct {
		in      string
		want    time.Time
		wantErr bool
	}{
		{in: "", want: time.Time{}},
		{in: "2026-01-02T15:00:00Z", want: time.Date(2026, 1, 2, 15, 0, 0, 0, time.UTC)},
		{in: "2026-01-02T20:00:00+05:00", want: time.Date(2026, 1, 2, 15, 0, 0, 0, time.UTC)},
		{in: "1767366000", want: time.Unix(1767366000, 0)},
		{in: "1767366000.25", want: time.Unix(1767366000, 250_000_000)},
		{in: "5m", want: now.Add(-5 * time.Minute)},
		{in: "yesterday", wantErr: true},
		{in: "-5m", wantErr: true},
		{in: "NaN", wantErr: true},
		{in: "1e300", wantErr: true},
	}
	for _, tt := range tests {
		got, err := parseSince(tt.in, now)

		if (err != nil) != tt.wantErr || !got.Equal(tt.want) {
			t.Errorf("parseSince(%q) = (%v, %v), want (%v, error %t)", tt.in, got, err, tt.want, tt.wantErr)
		}
	}
}

// The handler responds with the command's outcome, 404 for a service outside
// its project, 409 for a stopped one and 400 for a request without a service
// or command.
func TestExecHandler(t *testing.T) {
	tests := []struct {
		name       string
		state      string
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
			wantBody:   "no container of the service",
		},
		{
			name:       "not running",
			state:      "exited",
			body:       `{"service": "app", "cmd": ["true"]}`,
			wantStatus: http.StatusConflict,
			wantBody:   "not running",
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
			mux := newMux(t, &fakeDocker{state: tt.state})
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/docker/exec", bytes.NewBufferString(tt.body))

			mux.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus || !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Errorf("response = %d %s, want %d with %q", rec.Code, rec.Body.String(), tt.wantStatus, tt.wantBody)
			}
		})
	}
}

// The log is plain text; a bad parameter is 400 and a service outside the
// project 404.
func TestLogsHandler(t *testing.T) {
	tests := []struct {
		name       string
		query      string
		wantStatus int
		wantBody   string
	}{
		{name: "log", query: "service=app&since=5m&tail=10", wantStatus: http.StatusOK, wantBody: "out\nerr\n"},
		{name: "no service", query: "", wantStatus: http.StatusBadRequest, wantBody: "service must be provided"},
		{name: "bad since", query: "service=app&since=yesterday", wantStatus: http.StatusBadRequest, wantBody: "since"},
		{name: "bad tail", query: "service=app&tail=-1", wantStatus: http.StatusBadRequest, wantBody: "tail"},
		{name: "no such service", query: "service=db", wantStatus: http.StatusNotFound, wantBody: "no container"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mux := newMux(t, &fakeDocker{stdout: "out\n", stderr: "err\n"})
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/docker/logs?"+tt.query, nil)

			mux.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus || !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Errorf("response = %d %s, want %d with %q", rec.Code, rec.Body.String(), tt.wantStatus, tt.wantBody)
			}
			if tt.wantStatus == http.StatusOK && rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
				t.Errorf("Content-Type = %q, want plain text", rec.Header().Get("Content-Type"))
			}
		})
	}
}

// Stop and start answer with the number of containers and change their state;
// a request without a service is 400 and a service outside the project 404.
func TestControlHandler(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		body       string
		state      string
		wantStatus int
		wantBody   string
		wantState  string
	}{
		{
			name:       "stop",
			path:       "/api/docker/stop",
			body:       `{"service": "app"}`,
			wantStatus: http.StatusOK,
			wantBody:   `{"status":"ok","containers":1}`,
			wantState:  "exited",
		},
		{
			name:       "start",
			path:       "/api/docker/start",
			body:       `{"service": "app"}`,
			state:      "exited",
			wantStatus: http.StatusOK,
			wantBody:   `{"status":"ok","containers":1}`,
			wantState:  "running",
		},
		{
			name:       "no service",
			path:       "/api/docker/stop",
			body:       `{}`,
			wantStatus: http.StatusBadRequest,
			wantBody:   "service must be provided",
		},
		{
			name:       "no such service",
			path:       "/api/docker/start",
			body:       `{"service": "db"}`,
			wantStatus: http.StatusNotFound,
			wantBody:   "no container",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeDocker{state: tt.state}
			mux := newMux(t, fake)
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, tt.path, bytes.NewBufferString(tt.body))

			mux.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus || !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Errorf("response = %d %s, want %d with %q", rec.Code, rec.Body.String(), tt.wantStatus, tt.wantBody)
			}
			if tt.wantState != "" && fake.state != tt.wantState {
				t.Errorf("state = %q, want %q", fake.state, tt.wantState)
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
