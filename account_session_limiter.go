package main

import "sync"

// accountSessionLimiter bounds authenticated SSH sessions independently for
// each account. The global connection cap remains a separate admission guard.
type accountSessionLimiter struct {
	mu     sync.Mutex
	limit  int
	active map[string]int
}

func newAccountSessionLimiter(limit int) *accountSessionLimiter {
	if limit < 1 {
		limit = 1
	}
	return &accountSessionLimiter{limit: limit, active: make(map[string]int)}
}

func (l *accountSessionLimiter) Acquire(account string) bool {
	if l == nil || account == "" {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.active[account] >= l.limit {
		return false
	}
	l.active[account]++
	return true
}

func (l *accountSessionLimiter) Release(account string) {
	if l == nil || account == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if active := l.active[account]; active <= 1 {
		delete(l.active, account)
	} else {
		l.active[account] = active - 1
	}
}

func (l *accountSessionLimiter) Active(account string) int {
	if l == nil || account == "" {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.active[account]
}
