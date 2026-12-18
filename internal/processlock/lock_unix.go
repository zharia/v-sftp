//go:build unix

package processlock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/sys/unix"
)

// Acquire takes the shared Couchbase Lite/application storage-owner lock.
// The Couchbase Lite engine acquires it exactly once; daemon and FUSE callers
// must not wrap Open in another acquisition. Backup and restore use this file
// directly, while CompactFS additionally owns per-account raw-writeback locks.
func Acquire(storageDir string) (func() error, error) {
	if storageDir == "" {
		return nil, fmt.Errorf("storage directory is required for process lock")
	}
	if err := os.MkdirAll(storageDir, 0700); err != nil {
		return nil, fmt.Errorf("create storage directory for process lock: %w", err)
	}
	absoluteDir, err := filepath.Abs(storageDir)
	if err != nil {
		return nil, fmt.Errorf("resolve storage directory for process lock: %w", err)
	}
	canonicalDir, err := filepath.EvalSymlinks(absoluteDir)
	if err != nil {
		return nil, fmt.Errorf("canonicalise storage directory for process lock: %w", err)
	}
	path := filepath.Join(canonicalDir, ".v-sftp-process.lock")
	dirFD, err := unix.Open(canonicalDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("open storage directory %q without following symlinks: %w", canonicalDir, err)
	}
	var directoryStat unix.Stat_t
	if err := unix.Fstat(dirFD, &directoryStat); err != nil {
		_ = unix.Close(dirFD)
		return nil, fmt.Errorf("inspect storage directory for process lock: %w", err)
	}
	if directoryStat.Mode&unix.S_IFMT != unix.S_IFDIR {
		_ = unix.Close(dirFD)
		return nil, fmt.Errorf("storage path for process lock is not a directory: %s", canonicalDir)
	}
	if directoryStat.Mode&0077 != 0 {
		_ = unix.Close(dirFD)
		return nil, fmt.Errorf("storage directory %q has insecure permissions %04o; require 0700", canonicalDir, directoryStat.Mode&0777)
	}
	fd, err := unix.Openat(dirFD, ".v-sftp-process.lock", unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	dirCloseErr := unix.Close(dirFD)
	if err != nil {
		return nil, fmt.Errorf("open storage process lock %q without following symlinks: %w", path, err)
	}
	if dirCloseErr != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("close storage directory after opening process lock: %w", dirCloseErr)
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("inspect storage process lock %q: %w", path, err)
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("storage process lock %q is not a regular file", path)
	}
	if stat.Nlink != 1 {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("storage process lock %q has an unexpected hard-link count (%d)", path, stat.Nlink)
	}
	// O_CREAT's mode is ignored when the file already exists. Enforce the
	// intended confidentiality/integrity boundary on every acquisition.
	if err := unix.Fchmod(fd, 0600); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("restrict storage process lock permissions for %q: %w", path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("storage is already owned by another v-sftp process (lock %s): %w", path, err)
	}
	var once sync.Once
	var releaseErr error
	release := func() error {
		once.Do(func() {
			unlockErr := unix.Flock(int(f.Fd()), unix.LOCK_UN)
			closeErr := f.Close()
			if unlockErr != nil {
				releaseErr = fmt.Errorf("unlock storage process lock: %w", unlockErr)
			}
			if closeErr != nil {
				releaseErr = errors.Join(releaseErr, fmt.Errorf("close storage process lock: %w", closeErr))
			}
		})
		return releaseErr
	}
	return release, nil
}
