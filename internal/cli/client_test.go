package cli

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/manifest"
)

// TestDoRequest_Canceled: a canceled context stops the request of a client
// command before it reaches stend.
func TestDoRequest_Canceled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter,
		*http.Request) {
		t.Error("the request reached the server")
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := doRequest(ctx, "GET", srv.URL, "/", "", nil)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v, want %v", err, context.Canceled)
	}
}

// TestSidecarOpts_Find: in a project with a manifest the client commands
// talk to the sidecar of its stand, or of the copy --name names; --url and
// STEND_URL, both in URL, win, and a project without a manifest keeps the
// default.
// An answer that is cut off is an error, not a shorter answer.
func TestDoRequest_CutAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte(`{"rows":[{"id":1}`))
		}))
	defer srv.Close()
	out, err := doRequest(t.Context(), "QUERY", srv.URL, "/api/querier", "", nil)
	if !errors.Is(err, io.ErrUnexpectedEOF) || out != nil {
		t.Fatalf("doRequest = %q, %v, want no answer and an unexpected EOF", out, err)
	}
	if want := "QUERY " + srv.URL + "/api/querier"; !strings.Contains(err.Error(), want) {
		t.Errorf("error = %q, want it to name %q", err, want)
	}
}

func TestSidecarOpts_Find(t *testing.T) {
	const upB = "the stand stend-orders-api_b is not up: stend up --name b " +
		"starts it; --url names a stend that runs elsewhere"
	tests := []struct {
		name  string
		plain bool   // no manifest
		off   string // STEND_MANIFEST
		stand string // that is up; "" is none
		opts  sidecarOpts
		want  string
		err   string
	}{
		{name: "no manifest", plain: true, want: defaultStendURL},
		{name: "no manifest, --url", plain: true,
			opts: sidecarOpts{URL: "http://h:1/"}, want: "http://h:1"},
		{name: "no manifest, --name", plain: true,
			opts: sidecarOpts{Name: "b"},
			err:  "--name b: "},
		{name: "manifest off", off: "0", stand: "stend-orders-api",
			want: defaultStendURL},
		{name: "stand", stand: "stend-orders-api", want: "sidecar"},
		{name: "copy", stand: "stend-orders-api_b",
			opts: sidecarOpts{Name: "b"}, want: "sidecar"},
		{name: "--url in a project", stand: "stend-orders-api",
			opts: sidecarOpts{URL: "http://h:1"}, want: "http://h:1"},
		{name: "--url and --name", stand: "stend-orders-api_b",
			opts: sidecarOpts{URL: "http://h:1", Name: "b"},
			err: "--name b: --url or STEND_URL names the stend already, " +
				"http://h:1: leave one of them out"},
		{name: "copy not up", stand: "stend-orders-api",
			opts: sidecarOpts{Name: "b"}, err: upB},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := newEvents(t)
			srv := newSidecar(t, ev, http.StatusOK)
			root := t.TempDir()
			var tb *testbed
			if tt.plain {
				tb = &testbed{}
				t.Setenv(manifest.ManifestVar, "")
				t.Chdir(root)
			} else {
				tb = manifestBed(t, root, ev, srv)
				tb.d.services = map[string][]environ.Service{
					tt.stand: standServices(srv.addr())}
			}
			t.Setenv(manifest.ManifestVar, tt.off)
			got, err := tt.opts.find(t.Context(), func() (*stands, error) {
				if tb.s == nil {
					t.Error("a project without a manifest looks for stands")
				}
				return tb.s, nil
			})
			if tt.err != "" {
				if err == nil || !strings.HasPrefix(err.Error(), tt.err) {
					t.Fatalf("find = %q, %v; want %q", got, err, tt.err)
				}
				return
			}
			want := tt.want
			if want == "sidecar" {
				want = "http://" + srv.addr()
			}
			if err != nil || got != want {
				t.Errorf("find = %q, %v; want %s", got, err, want)
			}
		})
	}
}

// TestDBTruncate_Manifest: stend db truncate, as a process, reaches the
// sidecar of the stand of the project it runs in.
func TestDBTruncate_Manifest(t *testing.T) {
	ev := newEvents(t)
	srv := newSidecar(t, ev, http.StatusOK)
	_, port, err := net.SplitHostPort(srv.addr())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writeProject(t, root, map[string]string{".stend/stend.yaml": minimal,
		"docker-compose.yml": "services: {}\n"})
	bin := fakeBin(t, map[string]string{
		"docker": strings.NewReplacer("%d", port,
			"%%", "%").Replace(standDocker)})
	r := runStend(t, root, []string{"STEND_TEST_ROOT=" + root,
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")},
		"db", "truncate", "orders,items")
	if got := ev.list(t, root); r.code != 0 ||
		!slices.Equal(got, []string{"truncate orders,items"}) {
		t.Errorf("exit %d, sidecar got %q\nstdout:\n%s\nstderr:\n%s", r.code,
			got, r.stdout, r.stderr)
	}
}

// TestDBMutate_NotObject: a body that is not a JSON object, such as the null of
// jq for a missing key, is an error and no request.
func TestDBMutate_NotObject(t *testing.T) {
	for _, args := range [][]string{
		{"insert", "null"}, {"update", "null"}, {"insert", "[1]"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			r := runStend(t, t.TempDir(), nil, append([]string{"db"}, args...)...)
			if r.code != 1 || !strings.Contains(r.stderr, "parse the JSON body") ||
				strings.Contains(r.stderr, "goroutine") {
				t.Errorf("exit %d, want 1 and why; stderr:\n%s", r.code, r.stderr)
			}
		})
	}
}
