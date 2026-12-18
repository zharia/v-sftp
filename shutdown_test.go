package main

import (
	"net"
	"sync"
	"testing"
	"time"
)

func TestWaitForSessionDrainWaitsForGracefulCompletion(t *testing.T) {
	var sessions sync.WaitGroup
	sessions.Add(1)
	go func() {
		time.Sleep(15 * time.Millisecond)
		sessions.Done()
	}()
	forced := false
	if !waitForSessionDrain(&sessions, time.Second, func() { forced = true }) {
		t.Fatal("completed session was reported as forcibly closed")
	}
	if forced {
		t.Fatal("transport close callback ran despite graceful completion")
	}
}

func TestWaitForSessionDrainClosesTransportsAndWaitsForExit(t *testing.T) {
	var sessions sync.WaitGroup
	sessions.Add(1)
	serverConn, clientConn := net.Pipe()
	defer clientConn.Close()
	go func() {
		var one [1]byte
		_, _ = serverConn.Read(one[:])
		_ = serverConn.Close()
		sessions.Done()
	}()
	forced := false
	if waitForSessionDrain(&sessions, 15*time.Millisecond, func() {
		forced = true
		_ = clientConn.Close()
	}) {
		t.Fatal("blocked session was reported as gracefully drained")
	}
	if !forced {
		t.Fatal("transport close callback was not invoked after grace period")
	}
}

func TestConfiguredShutdownGracePeriodValidation(t *testing.T) {
	t.Setenv("SFTP_SHUTDOWN_GRACE_SECONDS", "")
	grace, err := configuredShutdownGracePeriod()
	if err != nil || grace != 20*time.Second {
		t.Fatalf("default shutdown grace = %s, err=%v; want 20s", grace, err)
	}
	t.Setenv("SFTP_SHUTDOWN_GRACE_SECONDS", "1")
	grace, err = configuredShutdownGracePeriod()
	if err != nil || grace != time.Second {
		t.Fatalf("one-second shutdown grace = %s, err=%v; want 1s", grace, err)
	}
	for _, invalid := range []string{"0", "31", "not-a-number"} {
		t.Setenv("SFTP_SHUTDOWN_GRACE_SECONDS", invalid)
		if _, err := configuredShutdownGracePeriod(); err == nil {
			t.Fatalf("invalid shutdown grace %q was accepted", invalid)
		}
	}
}
