package main

import (
	"fmt"
	"sync"
	"strings"
	"testing"
	"time"
)

func TestAuthAttemptLimiterEnforcesPerSourceWindow(t *testing.T) {
	limiter := newAuthAttemptLimiter(3, time.Minute, 8)
	now := time.Now()
	for i := 0; i < 3; i++ { if !limiter.Allow("192.0.2.10:1234", now) { t.Fatalf("attempt %d unexpectedly rejected", i+1) } }
	if limiter.Allow("192.0.2.10:4321", now) { t.Fatal("same source IP bypassed limit by changing source port") }
	if !limiter.Allow("192.0.2.11:1234", now) { t.Fatal("independent source was throttled") }
	if !limiter.Allow("192.0.2.10:1234", now.Add(time.Minute)) { t.Fatal("source limit did not reset after window") }
}

func TestAuthAttemptLimiterBoundsSourceMap(t *testing.T) {
	limiter := newAuthAttemptLimiter(2, time.Minute, 2)
	now := time.Now()
	if !limiter.Allow("192.0.2.1:1", now) || !limiter.Allow("192.0.2.2:1", now) { t.Fatal("initial sources rejected") }
	if limiter.Allow("192.0.2.3:1", now) { t.Fatal("new source accepted after map reached capacity") }
	if !limiter.Allow("192.0.2.3:1", now.Add(time.Minute)) { t.Fatal("expired entries were not reclaimed") }
}

func TestAuthAttemptLimiterConcurrentUse(t *testing.T) {
	const workers = 64
	limiter := newAuthAttemptLimiter(10, time.Minute, 4)
	now := time.Now()
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); if limiter.Allow("198.51.100.8:22", now) { mu.Lock(); accepted++; mu.Unlock() } }()
	}
	wg.Wait()
	if accepted != 10 { t.Fatalf("accepted %d concurrent attempts, want exactly 10", accepted) }
}


func TestAuthAttemptLimiterRejectsInvalidOrOversizedAccountKeys(t *testing.T) {
	limiter := newAuthAttemptLimiter(10, time.Minute, 8)
	now := time.Now()
	for _, username := range []string{"", "../alice", "alice@example.com", strings.Repeat("a", 65), "alice\n"} {
		if limiter.AllowAccount(username, now) {
			t.Fatalf("invalid account name %q was accepted by the limiter", username)
		}
	}
	if !limiter.AllowAccount("alice-01", now) {
		t.Fatal("valid account name was rejected after invalid inputs")
	}
}

func TestAuthSourceKeyIgnoresPort(t *testing.T) {
	if got := authSourceKey("[2001:db8::1]:22"); got != "2001:db8::1" { t.Fatalf("IPv6 source key = %q", got) }
	if got := authSourceKey("203.0.113.7:2222"); got != "203.0.113.7" { t.Fatalf("IPv4 source key = %q", got) }
	if got := authSourceKey(fmt.Sprint("opaque-source")); got != "opaque-source" { t.Fatalf("opaque source key = %q", got) }
}

func TestAuthAttemptLimiterEnforcesPerAccountAcrossSources(t *testing.T) {
	limiter := newAuthAttemptLimiter(2, time.Minute, 8)
	now := time.Now()
	if !limiter.AllowAccount("alice", now) { t.Fatal("first account attempt rejected") }
	if !limiter.AllowAccount("alice", now) { t.Fatal("second account attempt rejected") }
	if limiter.AllowAccount("alice", now) { t.Fatal("account limit bypassed by another source") }
	if !limiter.AllowAccount("bob", now) { t.Fatal("independent account was throttled") }
	if !limiter.AllowAccount("alice", now.Add(time.Minute)) { t.Fatal("account limit did not reset") }
}
