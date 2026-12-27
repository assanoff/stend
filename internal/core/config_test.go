package core

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestLoad_SidecarEnvFiles loads the module files that the compose driver
// writes for a generated sidecar, its golden files, as stend serve does in
// the sidecar: from the working directory.
func TestLoad_SidecarEnvFiles(t *testing.T) {
	for _, k := range []string{"DB_HOST", "DB_PORT", "DB_USER", "DB_PASS",
		"DB_NAME", "EVENTSOURCE_HOST", "EVENTSOURCE_PORT", "EVENTSOURCE_USER",
		"EVENTSOURCE_PASSWORD", "CENTRIFUGO_WS_URL", "CENTRIFUGO_TOKEN_SECRET",
		"CENTRIFUGO_SUBSCRIPTION_SECRET", "GRPC_TARGET", "GRPC_DESCRIPTORS"} {
		unsetenv(t, k)
	}
	t.Chdir(filepath.Join("..", "environ", "compose", "testdata", "sidecar",
		"default"))

	q := QuerierConfig{Enabled: true, Host: "postgres", Port: "5432",
		User: "orders", Pass: `s3cr$t #1 'x' "y" \z`, Name: "orders"}
	if got := loadQuerierConfig(); got != q {
		t.Errorf("querier: %+v, want %+v", got, q)
	}
	r := &rabbitMQConfig{Host: "rabbitmq", Port: "5672", User: "guest",
		Password: "guest"}
	if got := loadRabbitMQConfig(); !reflect.DeepEqual(got, r) {
		t.Errorf("rabbitmq: %+v, want %+v", got, r)
	}
	c := WebSocketConfig{Enabled: true,
		WSURL:              "ws://centrifugo:8000/connection/websocket",
		TokenSecret:        "token-secret",
		SubscriptionSecret: `ends-in\`}
	if got := loadCentrifugoConfig(); got != c {
		t.Errorf("centrifugo: %+v, want %+v", got, c)
	}
	g := GRPCConfig{Enabled: true, Target: "app:9090",
		Descriptors: "mocks/orders.binpb"}
	if got := loadGRPCConfig(); got != g {
		t.Errorf("grpc: %+v, want %+v", got, g)
	}
}

// unsetenv unsets the variable key until the test ends.
func unsetenv(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
}

// The gRPC bridge needs GRPC_TARGET, from grpc.env or from the environment.
func TestLoadGRPCConfig(t *testing.T) {
	on := GRPCConfig{Enabled: true, Target: "app:9090"}
	tests := []struct {
		name, file, target string // empty: no file, no variable
		want               GRPCConfig
	}{
		{"neither", "", "", GRPCConfig{}},
		{"environment", "", "app:9090", on},
		{"file", "GRPC_TARGET=app:9090\n", "", on},
		{"environment wins", "GRPC_TARGET=app:1\n", "app:9090", on},
		{"no target", "GRPC_DESCRIPTORS=a\n", "", GRPCConfig{}},
		{"not an env file", "{", "app:9090", GRPCConfig{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			unsetenv(t, "GRPC_DESCRIPTORS")
			unsetenv(t, "GRPC_TARGET")
			if tt.target != "" {
				t.Setenv("GRPC_TARGET", tt.target)
			}
			if tt.file != "" {
				err := os.WriteFile("grpc.env", []byte(tt.file), 0o600)
				if err != nil {
					t.Fatal(err)
				}
			}
			if got := loadGRPCConfig(); got != tt.want {
				t.Errorf("config = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// A centrifugo.env that lacks a variable leaves the module off, and the log
// names what is missing.
func TestLoadCentrifugoConfig_Incomplete(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, k := range []string{"CENTRIFUGO_WS_URL", "CENTRIFUGO_TOKEN_SECRET",
		"CENTRIFUGO_SUBSCRIPTION_SECRET"} {
		unsetenv(t, k)
	}
	err := os.WriteFile("centrifugo.env", []byte("CENTRIFUGO_WS_URL=ws://c\n"),
		0o600)
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	orig := slog.Default()
	t.Cleanup(func() { slog.SetDefault(orig) })
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))

	if got := loadCentrifugoConfig(); got != (WebSocketConfig{}) {
		t.Errorf("config = %+v, want none", got)
	}
	for _, want := range []string{"file=centrifugo.env",
		"CENTRIFUGO_TOKEN_SECRET", "CENTRIFUGO_SUBSCRIPTION_SECRET"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log %q, want %q in it", log.String(), want)
		}
	}
}

// The querier, the publisher and the consumer need all their variables, from
// the env file or from the environment, and the log names the host they use.
func TestLoadModuleConfig(t *testing.T) {
	modules := []struct {
		file, host string // host is the variable of the host
		keys       []string
		load       func() (host string, on bool)
	}{
		{
			file: "postgres.env", host: "DB_HOST",
			keys: []string{"DB_PORT", "DB_USER", "DB_PASS", "DB_NAME"},
			load: func() (string, bool) {
				c := loadQuerierConfig()
				return c.Host, c.Enabled
			},
		},
		{
			file: "rabbitmq.env", host: "EVENTSOURCE_HOST",
			keys: []string{"EVENTSOURCE_PORT", "EVENTSOURCE_USER",
				"EVENTSOURCE_PASSWORD"},
			load: func() (string, bool) {
				c := loadRabbitMQConfig()
				if c == nil {
					return "", false
				}
				return c.Host, true
			},
		},
	}
	tests := []struct {
		name string
		host string // in the environment; empty: not set
		rest bool   // the other variables are in the environment
		file string // the env file, %s is the variable of the host
		want string // the host; empty: the module is off
		log  string
	}{
		{name: "neither"},
		{name: "environment", host: "h1", rest: true, want: "h1",
			log: "host=h1"},
		{name: "file and environment", rest: true, file: "%s=h2\n",
			want: "h2", log: "host=h2"},
		{name: "environment wins", host: "h1", rest: true, file: "%s=h2\n",
			want: "h1", log: "host=h1"},
		{name: "a part of the environment", host: "h1", log: "incomplete"},
		{name: "a part of the file", file: "%s=h2\n", log: "incomplete"},
		{name: "not an env file", host: "h1", rest: true, file: "{",
			log: "Failed to load"},
	}
	for _, m := range modules {
		for _, tt := range tests {
			t.Run(m.file+"/"+tt.name, func(t *testing.T) {
				t.Chdir(t.TempDir())
				unsetenv(t, m.host)
				if tt.host != "" {
					t.Setenv(m.host, tt.host)
				}
				for _, k := range m.keys {
					unsetenv(t, k)
					if tt.rest {
						t.Setenv(k, "x")
					}
				}
				if tt.file != "" {
					err := os.WriteFile(m.file, []byte(strings.ReplaceAll(
						tt.file, "%s", m.host)), 0o600)
					if err != nil {
						t.Fatal(err)
					}
				}
				var log bytes.Buffer
				orig := slog.Default()
				t.Cleanup(func() { slog.SetDefault(orig) })
				slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))

				host, on := m.load()

				if host != tt.want || on != (tt.want != "") {
					t.Errorf("host %q, on %v; want %q", host, on, tt.want)
				}
				if !strings.Contains(log.String(), tt.log) ||
					tt.log == "" && log.Len() > 0 {
					t.Errorf("log %q, want %q", log.String(), tt.log)
				}
			})
		}
	}
}
