package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// mocksCommand is `stend mocks`: manages the mocks of the running stend (the
// mock server admin API under /api/mockserver).
type mocksCommand struct {
	List  mocksListCmd  `command:"list"  description:"list mocks (GET /api/mockserver/api/mocks)"`
	Load  mocksLoadCmd  `command:"load"  description:"load mocks from a YAML/JSON file"`
	Reset mocksResetCmd `command:"reset" description:"reset mocks (POST /api/mockserver/reset)"`
}

type mocksListCmd struct {
	clientOpts
}

func (c *mocksListCmd) Execute(_ []string) error {
	out, err := doRequest("GET", c.base(), "/api/mockserver/api/mocks", "", nil)
	if err != nil {
		return err
	}
	return printBytes(out)
}

type mocksLoadCmd struct {
	clientOpts
	Reset bool `long:"reset" description:"reset existing mocks before loading"`
	Args  struct {
		File string `positional-arg-name:"file" required:"yes" description:"YAML/JSON file with mocks"`
	} `positional-args:"yes" required:"yes"`
}

func (c *mocksLoadCmd) Execute(_ []string) error {
	data, err := os.ReadFile(c.Args.File)
	if err != nil {
		return err
	}
	// The mock server picks the format by Content-Type: application/json → JSON,
	// otherwise YAML. Set it from the file extension.
	ct := "application/x-yaml"
	if ext := strings.ToLower(filepath.Ext(c.Args.File)); ext == ".json" {
		ct = "application/json"
	}
	path := "/api/mockserver/mocks"
	if c.Reset {
		path += "?reset=true"
	}
	out, err := doRequest("POST", c.base(), path, ct, data)
	if err != nil {
		return err
	}
	return printBytes(out)
}

type mocksResetCmd struct {
	clientOpts
	Force bool `long:"force" description:"also reset locked mocks (?force=true)"`
}

func (c *mocksResetCmd) Execute(_ []string) error {
	path := "/api/mockserver/reset"
	if c.Force {
		path += "?force=true"
	}
	out, err := doRequest("POST", c.base(), path, "", nil)
	if err != nil {
		return err
	}
	if len(out) == 0 {
		fmt.Println("ok")
		return nil
	}
	return printBytes(out)
}
