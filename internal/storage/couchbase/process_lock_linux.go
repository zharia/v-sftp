//go:build linux

package couchbase

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// acquireProcessLock enforces the supported single-process deployment model.
// Couchbase Lite is embedded; recovery must never run concurrently with another
// v-sftp process against the same database directory.
func acquireProcessLock(directory string) (func() error, error) {
	path := filepath.Join(directory, ".v-sftp-process.lock")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil { return nil, fmt.Errorf("open Couchbase Lite process lock: %w", err) }
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("Couchbase Lite database directory is already owned by another v-sftp process: %w", err)
	}
	return func() error {
		unlockErr := syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		closeErr := file.Close()
		if unlockErr != nil { return fmt.Errorf("unlock Couchbase Lite database directory: %w", unlockErr) }
		if closeErr != nil { return fmt.Errorf("close Couchbase Lite process lock: %w", closeErr) }
		return nil
	}, nil
}
