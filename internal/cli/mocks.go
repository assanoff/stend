package cli

import (
	"os"
	"path/filepath"
	"strings"
)

// mocksCommand is `stend mocks`: manages the mocks of the running stend (the
// mock server admin API under /api/mockserver).
type mocksCommand struct {
	List  mocksListCommand  `command:"list"  description:"print the mocks of the current session as JSON"`
	Load  mocksLoadCommand  `command:"load"  description:"add the mocks of a YAML or JSON file"`
	Reset mocksResetCommand `command:"reset" description:"reset the sessions: without --force the locked mocks stay"`
}

type mocksListCommand struct {
	sidecarOpts
}

func (c *mocksListCommand) Execute(args []string) error {
	if err := noMore("mocks list", args); err != nil {
		return err
	}
	return c.send("GET", "/api/mockserver/api/mocks", "", nil)
}

type mocksLoadCommand struct {
	sidecarOpts

	Reset bool `long:"reset" description:"reset the mocks before loading"`
	Args  struct {
		File string `positional-arg-name:"file" required:"yes" description:"the YAML or JSON file with mocks"`
	} `positional-args:"yes" required:"yes"`
}

func (c *mocksLoadCommand) Execute(args []string) error {
	if err := noMore("mocks load", args); err != nil {
		return err
	}
	data, err := os.ReadFile(c.Args.File)
	if err != nil {
		return err
	}
	// The mock server reads JSON or YAML by the Content-Type.
	ct := "application/x-yaml"
	if strings.EqualFold(filepath.Ext(c.Args.File), ".json") {
		ct = "application/json"
	}
	path := "/api/mockserver/mocks"
	if c.Reset {
		path += "?reset=true"
	}
	return c.send("POST", path, ct, data)
}

type mocksResetCommand struct {
	sidecarOpts

	Force bool `long:"force" description:"also drop the locked mocks"`
}

func (c *mocksResetCommand) Execute(args []string) error {
	if err := noMore("mocks reset", args); err != nil {
		return err
	}
	path := "/api/mockserver/reset"
	if c.Force {
		path += "?force=true"
	}
	out, err := c.request("POST", path, "", nil)
	if err != nil {
		return err
	}
	if len(out) == 0 {
		out = []byte("ok")
	}
	return printBytes(out)
}
