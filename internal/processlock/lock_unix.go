//go:build unix

package processlock

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Acquire takes the repository-wide exclusive storage-owner lock. The lock
// file is deliberately outside either engine's internal lock namespace and
// is shared by the daemon, FUSE, migration, backup and restore utilities.
func Acquire(storageDir string) (func() error, error) {
	if storageDir == "" {
		return nil, fmt.Errorf("storage directory is required for process lock")
	}
	if err := os.MkdirAll(storageDir, 0700); err != nil {
		return nil, fmt.Errorf("create storage directory for process lock: %w", err)
	}
	absoluteDir, err := filepath.Abs(storageDir)
	if err != nil { return nil, fmt.Errorf("resolve storage directory for process lock: %w", err) }
	canonicalDir, err := filepath.EvalSymlinks(absoluteDir)
	if err != nil { return nil, fmt.Errorf("canonicalise storage directory for process lock: %w", err) }
	path := filepath.Join(canonicalDir, ".v-sftp-process.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("open storage process lock %q: %w", path, err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("storage is already owned by another v-sftp process (lock %s): %w", path, err)
	}
	var released bool
	release := func() error {
		if released { return nil }
		released = true
		unlockErr := unix.Flock(int(f.Fd()), unix.LOCK_UN)
		closeErr := f.Close()
		if unlockErr != nil { return fmt.Errorf("unlock storage process lock: %w", unlockErr) }
		if closeErr != nil { return fmt.Errorf("close storage process lock: %w", closeErr) }
		return nil
	}
	return release, nil
}
