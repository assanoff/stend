package cli

import (
	"encoding/json"
	"fmt"
)

// dbCommand is the `stend db` group: the querier from the terminal (an HTTP
// client to the running stend, /api/querier). Nested commands are go-flags
// subcommands.
type dbCommand struct {
	Query    dbQueryCmd    `command:"query"    description:"read: QUERY /api/querier (raw SQL) → rows"`
	Exec     dbExecCmd     `command:"exec"     description:"mutate with raw SQL: POST /api/querier → rows_affected"`
	Truncate dbTruncateCmd `command:"truncate" description:"TRUNCATE t1,t2 … CASCADE"`
	Insert   dbInsertCmd   `command:"insert"   description:"POST /api/querier {operation:insert, …} from the --json body"`
	Update   dbUpdateCmd   `command:"update"   description:"POST /api/querier {operation:update, …} from the --json body"`
}

// dbQueryCmd is `stend db query "<SELECT …>"`.
type dbQueryCmd struct {
	clientOpts
	Args struct {
		SQL string `positional-arg-name:"sql" required:"yes" description:"raw SELECT / read-only SQL"`
	} `positional-args:"yes" required:"yes"`
}

func (c *dbQueryCmd) Execute(_ []string) error {
	out, err := doRequest("QUERY", c.base(), "/api/querier", "text/plain", []byte(c.Args.SQL))
	if err != nil {
		return err
	}
	return printBytes(out)
}

// dbExecCmd is `stend db exec "<UPDATE/DELETE/… >"`.
type dbExecCmd struct {
	clientOpts
	Args struct {
		SQL string `positional-arg-name:"sql" required:"yes" description:"raw mutating SQL"`
	} `positional-args:"yes" required:"yes"`
}

func (c *dbExecCmd) Execute(_ []string) error {
	out, err := doRequest("POST", c.base(), "/api/querier", "text/plain", []byte(c.Args.SQL))
	if err != nil {
		return err
	}
	return printBytes(out)
}

// dbTruncateCmd is `stend db truncate t1,t2 [--restart-identity]`.
type dbTruncateCmd struct {
	clientOpts
	RestartIdentity bool `long:"restart-identity" description:"RESTART IDENTITY — reset SERIAL/BIGSERIAL counters"`
	Args            struct {
		Tables string `positional-arg-name:"t1,t2" required:"yes" description:"comma-separated tables"`
	} `positional-args:"yes" required:"yes"`
}

func (c *dbTruncateCmd) Execute(_ []string) error {
	tables := splitCSV(c.Args.Tables)
	if len(tables) == 0 {
		return fmt.Errorf("no tables given")
	}
	body, _ := json.Marshal(map[string]any{"operation": "truncate", "tables": tables, "restart_identity": c.RestartIdentity})
	out, err := doRequest("POST", c.base(), "/api/querier", "application/json", body)
	if err != nil {
		return err
	}
	return printBytes(out)
}

// dbInsertCmd / dbUpdateCmd are `stend db insert|update '<json>'`. The body is
// the unified querier model without the operation field (the CLI fills it in):
// `{"table":…,"rows":[…]}` for insert, `{"table":…,"set":…,"where":…}` for update.
type dbInsertCmd struct{ dbMutateJSON }

func (c *dbInsertCmd) Execute(_ []string) error { return c.run("insert") }

type dbUpdateCmd struct{ dbMutateJSON }

func (c *dbUpdateCmd) Execute(_ []string) error { return c.run("update") }

type dbMutateJSON struct {
	clientOpts
	Args struct {
		Body string `positional-arg-name:"json" required:"yes" description:"request body (unified JSON model, without operation)"`
	} `positional-args:"yes" required:"yes"`
}

func (c *dbMutateJSON) run(op string) error {
	var m map[string]any
	if err := json.Unmarshal([]byte(c.Args.Body), &m); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	m["operation"] = op
	body, _ := json.Marshal(m)
	out, err := doRequest("POST", c.base(), "/api/querier", "application/json", body)
	if err != nil {
		return err
	}
	return printBytes(out)
}
