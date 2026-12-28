package mockserver

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/assanoff/stend/internal/core"
	"github.com/assanoff/stend/internal/mock/engine"
)

// The mock port answers HTTP/1.1 and gRPC. The descriptor sets lie beside the
// mocks file, or in mocks/ when there is none: a broken one there is named.
func TestPlugin_MockPort(t *testing.T) {
	for file, dir := range map[string]string{"": "mocks",
		"rules/upstreams.yml": "rules"} {
		t.Run(dir, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("STEND_INITIAL_MOCKS", "")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			set := filepath.Join(dir, "broken.binpb")
			if err := os.WriteFile(set, []byte("no set"), 0o600); err != nil {
				t.Fatal(err)
			}
			addr := startPlugin(t, file)

			conn, err := grpc.NewClient("passthrough:///"+addr,
				grpc.WithTransportCredentials(insecure.NewCredentials()))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			_, err = healthpb.NewHealthClient(conn).Check(t.Context(),
				&healthpb.HealthCheckRequest{})
			if err == nil || !strings.Contains(err.Error(),
				"read descriptor set "+set) {
				t.Errorf("a gRPC call = %v, want an error that names %s", err,
					set)
			}

			r, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
				"http://"+addr+"/x", nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := http.DefaultClient.Do(r)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.ProtoMajor != 1 || resp.StatusCode != engine.StatusNoMatch {
				t.Errorf("a request = %s %s, want HTTP/1.1 %d", resp.Proto,
					resp.Status, engine.StatusNoMatch)
			}
		})
	}
}

// TestPlugin_MockHost: the mock port, of HTTP and gRPC alike, is on 127.0.0.1
// alone unless the settings name another address.
func TestPlugin_MockHost(t *testing.T) {
	for host, want := range map[string]string{
		"":        "127.0.0.1:0",
		"0.0.0.0": "0.0.0.0:0",
		"::1":     "[::1]:0",
	} {
		t.Run(host, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("STEND_INITIAL_MOCKS", "")
			p := New()
			err := p.Initialize(core.PluginConfig{Config: map[string]any{
				"mock_host": host, "mock_port": 0,
				"persistence_directory": t.TempDir()}})
			if err != nil {
				t.Fatal(err)
			}
			if got := p.engine.Addr; got != want {
				t.Errorf("the mocks listen on %s, want %s", got, want)
			}
			if err := p.Close(); err != nil {
				t.Error(err)
			}
		})
	}
}

// startPlugin starts the plugin with the mocks file and returns a loopback
// address of its mock port.
func startPlugin(t *testing.T, file string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := New()
	err = p.Initialize(core.PluginConfig{Config: map[string]any{
		"mock_port": 0, "initial_mocks_file": file,
		"persistence_directory": t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { // beside the port of the settings, whose number is not told
		defer close(done)
		_ = p.engine.Serve(l)
	}()
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
		<-done
	})
	return l.Addr().String()
}

// TestPlugin_MockPortTaken: the plugin does not start without its port, and the
// error names it.
func TestPlugin_MockPortTaken(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	p := New()
	err = p.Initialize(core.PluginConfig{Config: map[string]any{
		"mock_port":             l.Addr().(*net.TCPAddr).Port,
		"persistence_directory": t.TempDir()}})
	if err == nil {
		_ = p.Close()
		t.Fatal("Initialize() error = nil, want the port that is taken")
	}
	if !strings.Contains(err.Error(), l.Addr().String()) {
		t.Errorf("Initialize() error = %q, want it to name %s", err, l.Addr())
	}
}
