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
		"CENTRIFUGO_SUBSCRIPTION_SECRET"} {
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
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
}
