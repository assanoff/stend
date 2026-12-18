//go:build !unix

package manifest

import "io/fs"

// trusted tells whether stend reads a file of .stend/ with the info fi:
// every file, where files have no owner stend can check.
func trusted(fs.FileInfo) bool {
	return true
}

// owner names the owner of the file with the info fi in messages; trusted
// takes every file here, so no message needs it.
func owner(fs.FileInfo) string {
	return "another user"
}
