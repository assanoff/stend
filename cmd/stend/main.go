package main

import (
	"github.com/assanoff/stend/internal/cli"
)

// main is a thin entry point: all command routing lives in internal/cli
// (go-flags/skit config). The server is started with the `stend serve`
// subcommand; cli.Execute handles the process exit.
func main() {
	cli.Execute()
}
