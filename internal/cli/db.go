package cli

import (
	"encoding/json"
	"errors"
	"fmt"
)

// dbCommand is `stend db`: the querier of a stend that runs (/api/querier),
// from the command line.
type dbCommand struct {
	Query    dbQueryCommand    `command:"query"    description:"run read-only SQL and print the rows as JSON"`
	Exec     dbExecCommand     `command:"exec"     description:"run SQL that changes data and print rows_affected"`
	Truncate dbTruncateCommand `command:"truncate" description:"empty tables, with those that refer to them (TRUNCATE ... CASCADE)"`
	Insert   dbInsertCommand   `command:"insert"   description:"insert the rows of a JSON body: {\"table\": ..., \"rows\": [...]}"`
	Update   dbUpdateCommand   `command:"update"   description:"update rows by a JSON body: {\"table\": ..., \"set\": ..., \"where\": ...}"`
}

// dbQueryCommand is `stend db query`.
type dbQueryCommand struct {
	sidecarOpts

	Args struct {
		SQL string `positional-arg-name:"sql" required:"yes" description:"the SQL, one argument"`
	} `positional-args:"yes" required:"yes"`
}

func (c *dbQueryCommand) Execute(args []string) error {
	if err := noMore("db query", args); err != nil {
		return err
	}
	return c.send("QUERY", "/api/querier", "text/plain", []byte(c.Args.SQL))
}

// dbExecCommand is `stend db exec`.
type dbExecCommand struct {
	sidecarOpts

	Args struct {
		SQL string `positional-arg-name:"sql" required:"yes" description:"the SQL, one argument"`
	} `positional-args:"yes" required:"yes"`
}

func (c *dbExecCommand) Execute(args []string) error {
	if err := noMore("db exec", args); err != nil {
		return err
	}
	return c.send("POST", "/api/querier", "text/plain", []byte(c.Args.SQL))
}

// dbTruncateCommand is `stend db truncate`.
type dbTruncateCommand struct {
	sidecarOpts

	RestartIdentity bool `long:"restart-identity" description:"reset the sequences of the tables too (RESTART IDENTITY)"`
	Args            struct {
		Tables string `positional-arg-name:"t1,t2" required:"yes" description:"the tables, separated by commas"`
	} `positional-args:"yes" required:"yes"`
}

func (c *dbTruncateCommand) Execute(args []string) error {
	if err := noMore("db truncate", args); err != nil {
		return err
	}
	tables := splitCSV(c.Args.Tables)
	if len(tables) == 0 {
		return errors.New("no tables given")
	}
	return c.sendJSON("/api/querier", map[string]any{
		"operation":        "truncate",
		"tables":           tables,
		"restart_identity": c.RestartIdentity,
	})
}

// dbInsertCommand is `stend db insert`.
type dbInsertCommand struct{ dbMutateJSON }

func (c *dbInsertCommand) Execute(args []string) error {
	return c.run("insert", args)
}

// dbUpdateCommand is `stend db update`.
type dbUpdateCommand struct{ dbMutateJSON }

func (c *dbUpdateCommand) Execute(args []string) error {
	return c.run("update", args)
}

// dbMutateJSON is a command whose argument is the JSON model of the querier
// without its operation, which run adds.
type dbMutateJSON struct {
	sidecarOpts

	Args struct {
		Body string `positional-arg-name:"json" required:"yes" description:"the body of POST /api/querier without its operation"`
	} `positional-args:"yes" required:"yes"`
}

func (c *dbMutateJSON) run(op string, args []string) error {
	if err := noMore("db "+op, args); err != nil {
		return err
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(c.Args.Body), &m); err != nil {
		return fmt.Errorf("parse the JSON body: %w", err)
	}
	if m == nil {
		return errors.New("parse the JSON body: want an object, got null")
	}
	m["operation"] = op
	return c.sendJSON("/api/querier", m)
}
