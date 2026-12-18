//go:build linux

package couchbase

import (
	"testing"

	"codelabs.co.zm/v-sftp/internal/processlock"
)

func TestAcquireProcessLockEnforcesSingleOwner(t *testing.T) {
	directory := privateStorageTempDir(t)
	release, err := acquireProcessLock(directory)
	if err != nil {
		t.Fatalf("acquire initial process lock: %v", err)
	}
	if _, err := acquireProcessLock(directory); err == nil {
		t.Fatal("second process lock owner was accepted")
	}
	if err := release(); err != nil {
		t.Fatalf("release initial process lock: %v", err)
	}
	releaseAgain, err := acquireProcessLock(directory)
	if err != nil {
		t.Fatalf("acquire process lock after release: %v", err)
	}
	if err := releaseAgain(); err != nil {
		t.Fatalf("release second process lock: %v", err)
	}
}

func TestCouchbaseOpenAndExternalOwnerUseOneSharedLock(t *testing.T) {
	directory := privateStorageTempDir(t)
	engine, err := Open(directory, "shared-owner-test")
	if err != nil {
		t.Fatalf("open Couchbase Lite with shared process lock: %v", err)
	}
	if _, err := processlock.Acquire(directory); err == nil {
		_ = engine.Close()
		t.Fatal("external owner acquired a second lock while Couchbase Lite was open")
	}
	if err := engine.Close(); err != nil {
		t.Fatalf("close Couchbase Lite: %v", err)
	}
	release, err := processlock.Acquire(directory)
	if err != nil {
		t.Fatalf("shared process lock was not released after engine close: %v", err)
	}
	if err := release(); err != nil {
		t.Fatalf("release external owner: %v", err)
	}
}
