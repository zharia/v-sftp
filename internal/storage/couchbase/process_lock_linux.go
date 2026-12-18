//go:build linux

package couchbase

import "codelabs.co.zm/v-sftp/internal/processlock"

// acquireProcessLock delegates to the single hardened lock implementation.
// It is acquired exactly once by the Couchbase Lite engine; daemon and FUSE
// callers must not take a second lock around Open.
func acquireProcessLock(directory string) (func() error, error) {
	return processlock.Acquire(directory)
}
