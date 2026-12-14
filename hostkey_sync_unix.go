//go:build !windows

package main

import (
	"os"
	"path/filepath"
)

// syncHostKeyDirectory makes the newly created host-key directory entry durable.
func syncHostKeyDirectory(keyPath string) error {
	dir, err := os.Open(filepath.Dir(keyPath))
	if err != nil { return err }
	defer dir.Close()
	return dir.Sync()
}

// syncRootDirectory persists a rooted directory-entry update after atomic publication.
func syncRootDirectory(root *os.Root, directory string) error {
	dir, err := root.Open(directory)
	if err != nil { return err }
	defer dir.Close()
	return dir.Sync()
}
