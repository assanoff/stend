//go:build !unix

package compose

import "io/fs"

// inode returns "": only Unix numbers its files. A directory that was
// replaced is not noticed then, one that was added or removed is.
func inode(fs.FileInfo) string { return "" }
