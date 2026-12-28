// Package projectfile writes files of the project that the modules of the
// sidecar edit. In a stand that is root writing into the checkout of a user, who
// goes on working with the files: so a file keeps its mode and owner, and a new
// file or directory gets the owner of the directory it is in.
package projectfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Modes of what is new.
const (
	fileMode = 0o644
	dirMode  = 0o755
)

// Write replaces the file at path with data at once: a reader sees the old text
// or the new one. A missing directory is created. An error leaves the file as it
// was.
func Write(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := MkdirAll(dir); err != nil {
		return err
	}
	mode := fs.FileMode(fileMode)
	like, err := os.Stat(path)
	switch {
	case err == nil:
		mode = like.Mode().Perm()
	case errors.Is(err, fs.ErrNotExist):
		like, err = os.Stat(dir)
	}
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".stend-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // gone after the rename
	if err := fill(tmp, data, mode, like); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Create writes a new file. When path is taken the error is fs.ErrExist, and
// what is there stays as it is.
func Create(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := MkdirAll(dir); err != nil {
		return err
	}
	like, err := os.Stat(dir)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return err
	}
	if err := fill(f, data, fileMode, like); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

// fill writes data to f, gives it the mode and the owner of like, and closes it.
func fill(f *os.File, data []byte, mode fs.FileMode, like fs.FileInfo) error {
	_, err := f.Write(data)
	if err := errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("write %s: %w", f.Name(), err)
	}
	if err := os.Chmod(f.Name(), mode); err != nil {
		return err
	}
	// Only root may give a file away: written by another user it is theirs.
	_ = copyOwner(f.Name(), like)
	return nil
}

// MkdirAll creates the directory at path with its missing parents.
func MkdirAll(path string) error {
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		return nil
	}
	parent := filepath.Dir(path)
	if parent != path {
		if err := MkdirAll(parent); err != nil {
			return err
		}
	}
	err := os.Mkdir(path, dirMode)
	if errors.Is(err, fs.ErrExist) {
		// Made by another request meanwhile, or not a directory: the write tells.
		return nil
	}
	if err != nil {
		return err
	}
	like, err := os.Stat(parent)
	if err != nil {
		return err
	}
	_ = copyOwner(path, like) // as in fill
	return nil
}
