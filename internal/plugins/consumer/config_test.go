package consumer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeConfig returns the path of a consumer config that holds text.
func writeConfig(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), defaultConfigFile)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestLoadConfig reads the configs there are, the example and the one the
// compose driver writes, and what a person may write by hand.
func TestLoadConfig(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	defaults := consumerConfig{Name: "exchange:queue", Exchange: "exchange",
		RoutingKey: "routing.key", Queue: "queue", ExchangeType: "direct"}
	tests := []struct {
		name string
		path string
		want []consumerConfig
	}{
		{
			name: "the example",
			path: filepath.Join(root, "consumer-config.yml.example"),
			want: []consumerConfig{
				{Name: "notifications", Exchange: "notifications",
					RoutingKey: "notification.created",
					Queue:      "notification_queue", ExchangeType: "direct"},
				{Name: "events", Exchange: "events", RoutingKey: "event.#",
					Queue: "event_queue", ExchangeType: "topic"},
			},
		},
		{
			name: "of the compose driver",
			path: filepath.Join(root, "internal", "environ", "compose",
				"testdata", "sidecar", "default", defaultConfigFile),
			want: []consumerConfig{
				{Name: "orders", Exchange: "orders", RoutingKey: "order.#",
					Queue: "stend.orders", ExchangeType: "topic"},
				{Name: "payments:queue", Exchange: "payments",
					RoutingKey: "routing.key", Queue: "queue",
					ExchangeType: "direct"},
			},
		},
		{
			name: "defaults",
			path: writeConfig(t, "consumers: [{}]"),
			want: []consumerConfig{defaults},
		},
		{
			name: "scalars that are no strings, an anchor, unknown keys",
			path: writeConfig(t, "# comment\r\nversion: 2\r\nconsumers:\r\n"+
				"  - &a {name: 007, exchange: yes, queue: 1.50, "+
				"routing_key: \"#\", exchange_type: topic, extra: [1]}\r\n"+
				"  - <<: *a\r\n    name: 'it''s'\r\n    routing_key: >-\r\n"+
				"      orders.*\r\n    queue: ~\r\n"),
			want: []consumerConfig{
				{Name: "007", Exchange: "yes", RoutingKey: "#", Queue: "1.50",
					ExchangeType: "topic"},
				{Name: "it's", Exchange: "yes", RoutingKey: "orders.*",
					Queue: "queue", ExchangeType: "topic"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadConfig(tt.path)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

// TestLoadConfig_Errors: a config without consumers, or with one that cannot
// be read, is refused with the place of the error.
func TestLoadConfig_Errors(t *testing.T) {
	tests := []struct{ name, text, want string }{
		{"empty", "", "no consumers in "},
		{"no consumers", "consumers: []", "no consumers in "},
		{"two of a name", "consumers: [{name: a}, {name: a}]",
			"duplicate consumer name in "},
		{"not yaml", "consumers:\n  - name: a\n\tqueue: b\n", "yaml: line 2: "},
		{"a wrong type", "consumers:\n  - name: [a]\n", "yaml: unmarshal errors:\n" +
			"  line 2: cannot unmarshal !!seq into string"},
		{"a key twice", "consumers:\n  - name: a\n    name: b\n",
			`line 3: mapping key "name" already defined at line 2`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadConfig(writeConfig(t, tt.text))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %+v, %v, want an error with %q", got, err, tt.want)
			}
		})
	}
}
