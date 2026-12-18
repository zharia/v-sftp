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
