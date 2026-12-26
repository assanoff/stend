//go:build !unix

package mockserver

import "io/fs"

// copyOwner does nothing where files have no user and group to copy.
func copyOwner(string, fs.FileInfo) error { return nil }
