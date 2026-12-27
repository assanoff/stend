package cli

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
)

// publishCommand is `stend publish`: publishes a message to the broker through
// the running stend (POST /api/publisher/publish).
type publishCommand struct {
	sidecarOpts
	Exchange   string `long:"exchange"    short:"e" required:"yes" value-name:"NAME" description:"the exchange"`
	RoutingKey string `long:"routing-key" short:"k" required:"yes" value-name:"KEY" description:"the routing key"`
	Payload    string `long:"payload"     short:"p" required:"yes" value-name:"JSON|@FILE" description:"the JSON body, or @ and the file that holds it"`
}

func (c *publishCommand) Execute(_ []string) error {
	payload, err := readMaybeFile(c.Payload)
	if err != nil {
		return err
	}
	if !json.Valid(payload) {
		return errors.New("payload is not valid JSON")
	}
	body, err := json.Marshal(struct {
		Exchange   string          `json:"exchange"`
		RoutingKey string          `json:"routing_key"`
		Payload    json.RawMessage `json:"payload"`
	}{c.Exchange, c.RoutingKey, json.RawMessage(payload)})
	if err != nil {
		return err
	}
	return c.send("POST", "/api/publisher/publish", "application/json", body)
}

// readMaybeFile returns the contents of the file s names after an @, else s
// itself.
func readMaybeFile(s string) ([]byte, error) {
	if after, ok := strings.CutPrefix(s, "@"); ok {
		return os.ReadFile(after)
	}
	return []byte(s), nil
}
