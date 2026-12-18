package cli

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/assanoff/stend/internal/scaffold"
	"github.com/assanoff/stend/internal/version"
)

// initCommand is `stend init`.
type initCommand struct {
	Dir       string `long:"dir" value-name:"DIR" description:"directory of tests/, mocks/ and scenarios/ (default: . when tests/ holds hurl files or with --source, else e2e)"`
	Source    string `long:"source" value-name:"DIR|URL" description:"the sources of the application, a directory or a git URL, for tests in a repository of their own"`
	App       string `long:"app" value-name:"SERVICE" description:"the compose service of the application, when not one service alone has build; a new name adds it in .stend/compose.yml"`
	Workspace bool   `long:"workspace" description:"write only .stend/workspace.yaml, the defaults of the projects below, in the root of a repository of tests of many applications"`
}

// Execute writes .stend/ of the project in the working directory and
// prints what it wrote and what is left to fill in.
func (c *initCommand) Execute(args []string) error {
	if err := noMore("init", args); err != nil {
		return err
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt,
		syscall.SIGTERM)
	defer stop()
	r, err := scaffold.Init(ctx, scaffold.Options{
		Root:      dir,
		Dir:       c.Dir,
		Source:    c.Source,
		App:       c.App,
		Workspace: c.Workspace,
		Version:   version.String(),
		Environ:   startEnviron,
	})
	if r != nil {
		r.Print(os.Stdout)
	}
	return err
}
