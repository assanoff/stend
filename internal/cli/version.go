package cli

import (
	"fmt"

	"github.com/assanoff/stend/internal/version"
)

// versionCommand is `stend version`.
type versionCommand struct{}

// Execute prints the version the binary was built from.
func (c *versionCommand) Execute(_ []string) error {
	fmt.Println(version.String())
	return nil
}
