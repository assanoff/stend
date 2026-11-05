package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// publishCommand is `stend publish`: publishes a message to the broker through
// the running stend (POST /api/publisher/publish).
type publishCommand struct {
	clientOpts
	Exchange   string `long:"exchange"    short:"e" required:"yes" description:"exchange name"`
	RoutingKey string `long:"routing-key" short:"k" required:"yes" description:"routing key"`
	Payload    string `long:"payload"     short:"p" required:"yes" description:"JSON body or @file"`
}

func (c *publishCommand) Execute(_ []string) error {
	payload, err := readMaybeFile(c.Payload)
	if err != nil {
		return err
	}
	if !json.Valid(payload) {
		return fmt.Errorf("payload is not valid JSON")
	}
	body, err := json.Marshal(struct {
		Exchange   string          `json:"exchange"`
		RoutingKey string          `json:"routing_key"`
		Payload    json.RawMessage `json:"payload"`
	}{c.Exchange, c.RoutingKey, json.RawMessage(payload)})
	if err != nil {
		return err
	}
	out, err := doRequest("POST", c.base(), "/api/publisher/publish", "application/json", body)
	if err != nil {
		return err
	}
	return printBytes(out)
}

// readMaybeFile returns the file contents if s starts with '@', otherwise s itself.
func readMaybeFile(s string) ([]byte, error) {
	if after, ok := strings.CutPrefix(s, "@"); ok {
		return os.ReadFile(after)
	}
	return []byte(s), nil
}
