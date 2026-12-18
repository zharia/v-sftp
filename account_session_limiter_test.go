package main

import (
	"sync"
	"testing"
)

func TestAccountSessionLimiterEnforcesConcurrentPerAccountCap(t *testing.T) {
	const limit = 7
	const contenders = 64
	limiter := newAccountSessionLimiter(limit)
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := 0
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if limiter.Acquire("alice") {
				mu.Lock()
				accepted++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if accepted != limit || limiter.Active("alice") != limit {
		t.Fatalf("accepted=%d active=%d, want cap %d", accepted, limiter.Active("alice"), limit)
	}
	if !limiter.Acquire("bob") || limiter.Active("bob") != 1 {
		t.Fatal("one account's cap incorrectly blocked an independent account")
	}
	for i := 0; i < limit; i++ {
		limiter.Release("alice")
	}
	if limiter.Active("alice") != 0 {
		t.Fatalf("alice active count after release = %d, want 0", limiter.Active("alice"))
	}
	if !limiter.Acquire("alice") {
		t.Fatal("released account slot was not reusable")
	}
	limiter.Release("alice")
	limiter.Release("bob")
}

func TestAccountSessionLimiterRejectsEmptyIdentityAndDoesNotUnderflow(t *testing.T) {
	limiter := newAccountSessionLimiter(2)
	if limiter.Acquire("") {
		t.Fatal("empty account identity was accepted")
	}
	limiter.Release("missing")
	if limiter.Active("missing") != 0 {
		t.Fatal("release of missing account created an active entry")
	}
}
