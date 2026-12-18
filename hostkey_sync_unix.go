//go:build unix

package main

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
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


// openHostKeyNoFollow closes the Lstat/Open race: the final component must
// still be a regular file, not a symlink, at the instant the kernel opens it.
func openHostKeyNoFollow(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}
