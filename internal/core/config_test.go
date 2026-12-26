package core

import (
	"os"
	"path/filepath"
	"reflect"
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

	q := &QuerierConfig{Enabled: true, Host: "postgres", Port: "5432",
		User: "orders", Pass: `s3cr$t #1 'x' "y" \z`, Name: "orders"}
	if got := loadQuerierConfig(); !reflect.DeepEqual(got, q) {
		t.Errorf("querier: %+v, want %+v", got, q)
	}
	r := &rabbitMQConfig{Host: "rabbitmq", Port: "5672", User: "guest",
		Password: "guest"}
	if got := loadRabbitMQConfig(); !reflect.DeepEqual(got, r) {
		t.Errorf("rabbitmq: %+v, want %+v", got, r)
	}
	c := &WebSocketConfig{Enabled: true,
		WSURL:              "ws://centrifugo:8000/connection/websocket",
		TokenSecret:        "token-secret",
		SubscriptionSecret: `ends-in\`}
	if got := loadCentrifugoConfig(); !reflect.DeepEqual(got, c) {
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
