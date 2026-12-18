package main

import (
	"net"
	"strings"
	"sync"
	"time"
)

// authAttemptLimiter applies a bounded per-source fixed-window limit. The
// entry cap prevents unauthenticated clients from growing the map without
// bound; when full, unknown sources are rejected until entries expire.
type authAttemptLimiter struct {
	mu sync.Mutex
	entries map[string]authAttemptWindow
	limit int
	window time.Duration
	maxEntries int
}

type authAttemptWindow struct {
	started time.Time
	count int
}

func newAuthAttemptLimiter(limit int, window time.Duration, maxEntries int) *authAttemptLimiter {
	return &authAttemptLimiter{entries: make(map[string]authAttemptWindow), limit: limit, window: window, maxEntries: maxEntries}
}

func authSourceKey(remote string) string {
	host, _, err := net.SplitHostPort(remote)
	if err == nil { return strings.Trim(host, "[]") }
	return remote
}

func (l *authAttemptLimiter) Allow(remote string, now time.Time) bool {
	return l.allowKey("source:"+authSourceKey(remote), now)
}

func (l *authAttemptLimiter) AllowAccount(username string, now time.Time) bool {
	if !validAuthUsername(username) { return false }
	return l.allowKey("account:"+strings.ToLower(username), now)
}

func validAuthUsername(username string) bool {
	if len(username) == 0 || len(username) > 64 {
		return false
	}
	for i := 0; i < len(username); i++ {
		c := username[i]
		alphaNumeric := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if i == 0 {
			if !alphaNumeric { return false }
			continue
		}
		if !alphaNumeric && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func (l *authAttemptLimiter) allowKey(key string, now time.Time) bool {
	if l == nil || l.limit <= 0 || l.window <= 0 || l.maxEntries <= 0 { return false }
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, exists := l.entries[key]
	if exists && now.Sub(entry.started) >= l.window {
		entry = authAttemptWindow{}
		exists = false
	}
	if !exists {
		if len(l.entries) >= l.maxEntries {
			for source, candidate := range l.entries {
				if now.Sub(candidate.started) >= l.window { delete(l.entries, source) }
			}
			if len(l.entries) >= l.maxEntries { return false }
		}
		entry.started = now
	}
	if entry.count >= l.limit {
		if exists { l.entries[key] = entry }
		return false
	}
	entry.count++
	l.entries[key] = entry
	return true
}
