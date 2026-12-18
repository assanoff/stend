//go:build !unix

package manifest

import "io/fs"

// trusted tells whether stend reads the file at path, a file of .stend/
// with the info fi: every file, where files have no owner stend can check.
func trusted(string, fs.FileInfo) bool {
	return true
}

// owner names the owner of the file at path with the info fi in messages;
// trusted takes every file here, so no message needs it.
func owner(string, fs.FileInfo) string {
	return "another user"
}
