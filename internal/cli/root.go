// Package cli is stend's command-line interface built on go-flags (the skit
// idiom): configuration and subcommands are declared with go-flags tags, each
// subcommand implements flags.Commander, and skit `config` parses
// flags+env+dotenv and dispatches Execute of the active command. The server is
// started with the `stend serve` subcommand (this is how projects run it).
package cli

import (
	"fmt"
	"os"

	skconfig "github.com/assanoff/skit/config"
)

// Opts declares the available subcommands. Server flags live on ServeCommand
// (it embeds core.Options), so there are no global settings at the top level.
type Opts struct {
	Serve    ServeCommand    `command:"serve"    description:"start the server (mock engine + querier + publisher/consumer + websocket + admin API)"`
	Run      runCommand      `command:"run"      description:"run a .hurl file or directory"`
	Suite    suiteCommand    `command:"suite"    description:"run a test suite (discover + remigrate hook)"`
	Mocks    mocksCommand    `command:"mocks"    description:"manage mocks: load|list|reset"`
	DB       dbCommand       `command:"db"       description:"querier from the CLI: query|truncate|exec|insert|update"`
	Publish  publishCommand  `command:"publish"  description:"publish a message to the broker"`
	Scenario scenarioCommand `command:"scenario" description:"scenarios: run|compile|import"`
	Report   reportCommand   `command:"report"   description:"HTML report: open"`
	Coverage coverageCommand `command:"coverage" description:"service code coverage from e2e tests: report|open"`
	Version  versionCommand  `command:"version"  description:"print the version"`
}

// Execute loads .env, parses flags/env and runs the selected subcommand
// (go-flags via skit config calls Execute of the active command). The process
// exits here: --help → 0, a parse or command error → 1.
func Execute() {
	var opts Opts
	if err := skconfig.Parse(&opts, ".env"); err != nil {
		if skconfig.IsHelp(err) {
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
