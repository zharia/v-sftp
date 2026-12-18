//go:build linux

package couchbase

import "testing"

func TestAcquireProcessLockEnforcesSingleOwner(t *testing.T) {
	directory := t.TempDir()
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
