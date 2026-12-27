package cli

import (
	"encoding/json"
	"errors"
	"fmt"
)

// dbCommand is `stend db`: the querier of a stend that runs (/api/querier),
// from the command line.
type dbCommand struct {
	Query    dbQueryCmd    `command:"query"    description:"run read-only SQL and print the rows as JSON"`
	Exec     dbExecCmd     `command:"exec"     description:"run SQL that changes data and print rows_affected"`
	Truncate dbTruncateCmd `command:"truncate" description:"empty tables, with those that refer to them (TRUNCATE ... CASCADE)"`
	Insert   dbInsertCmd   `command:"insert"   description:"insert the rows of a JSON body: {\"table\": ..., \"rows\": [...]}"`
	Update   dbUpdateCmd   `command:"update"   description:"update rows by a JSON body: {\"table\": ..., \"set\": ..., \"where\": ...}"`
}

// dbQueryCmd is `stend db query`.
type dbQueryCmd struct {
	sidecarOpts
	Args struct {
		SQL string `positional-arg-name:"sql" required:"yes" description:"the SQL, one argument"`
	} `positional-args:"yes" required:"yes"`
}

func (c *dbQueryCmd) Execute(_ []string) error {
	return c.send("QUERY", "/api/querier", "text/plain", []byte(c.Args.SQL))
}

// dbExecCmd is `stend db exec`.
type dbExecCmd struct {
	sidecarOpts
	Args struct {
		SQL string `positional-arg-name:"sql" required:"yes" description:"the SQL, one argument"`
	} `positional-args:"yes" required:"yes"`
}

func (c *dbExecCmd) Execute(_ []string) error {
	return c.send("POST", "/api/querier", "text/plain", []byte(c.Args.SQL))
}

// dbTruncateCmd is `stend db truncate`.
type dbTruncateCmd struct {
	sidecarOpts
	RestartIdentity bool `long:"restart-identity" description:"reset the sequences of the tables too (RESTART IDENTITY)"`
	Args            struct {
		Tables string `positional-arg-name:"t1,t2" required:"yes" description:"the tables, separated by commas"`
	} `positional-args:"yes" required:"yes"`
}

func (c *dbTruncateCmd) Execute(_ []string) error {
	tables := splitCSV(c.Args.Tables)
	if len(tables) == 0 {
		return errors.New("no tables given")
	}
	body, _ := json.Marshal(map[string]any{"operation": "truncate",
		"tables": tables, "restart_identity": c.RestartIdentity})
	return c.send("POST", "/api/querier", "application/json", body)
}

// dbInsertCmd is `stend db insert`.
type dbInsertCmd struct{ dbMutateJSON }

func (c *dbInsertCmd) Execute(_ []string) error { return c.run("insert") }

// dbUpdateCmd is `stend db update`.
type dbUpdateCmd struct{ dbMutateJSON }

func (c *dbUpdateCmd) Execute(_ []string) error { return c.run("update") }

// dbMutateJSON is a command whose argument is the JSON model of the querier
// without its operation, which run adds.
type dbMutateJSON struct {
	sidecarOpts
	Args struct {
		Body string `positional-arg-name:"json" required:"yes" description:"the body of POST /api/querier without its operation"`
	} `positional-args:"yes" required:"yes"`
}

func (c *dbMutateJSON) run(op string) error {
	var m map[string]any
	if err := json.Unmarshal([]byte(c.Args.Body), &m); err != nil {
		return fmt.Errorf("parse the JSON body: %w", err)
	}
	m["operation"] = op
	body, _ := json.Marshal(m)
	return c.send("POST", "/api/querier", "application/json", body)
}
