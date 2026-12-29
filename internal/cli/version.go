package cli

import (
	"fmt"

	"github.com/assanoff/stend/internal/version"
)

// versionCommand is `stend version`.
type versionCommand struct{}

// Execute prints the version the binary was built from.
func (c *versionCommand) Execute(args []string) error {
	if err := noMore("version", args); err != nil {
		return err
	}
	fmt.Println(version.String())
	return nil
}
