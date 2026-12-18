//go:build !unix

package manifest

import "io/fs"

// trusted tells whether stend reads a file of .stend/ with the info fi:
// every file, where files have no owner stend can check.
func trusted(fs.FileInfo) bool {
	return true
}
