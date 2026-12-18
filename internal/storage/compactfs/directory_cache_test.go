package compactfs

import (
	"testing"

	"codelabs.co.zm/v-sftp/internal/storage"
)

func TestDirectoryListingCacheReturnsCopies(t *testing.T) {
	cache := newDirectoryListingCache()
	entries := []storage.Entry{{Name: "alpha"}}
	if !cache.SetIfUnchanged("1", 0, entries) {
		t.Fatal("expected cache insertion")
	}
	entries[0].Name = "mutated"
	got, _, ok := cache.Get("1")
	if !ok {
		t.Fatal("expected cache hit")
	}
	if got[0].Name != "alpha" {
		t.Fatalf("cached entry was aliased: got %q", got[0].Name)
	}
	got[0].Name = "caller-mutated"
	again, _, ok := cache.Get("1")
	if !ok || again[0].Name != "alpha" {
		t.Fatalf("returned slice was aliased: entries=%v hit=%v", again, ok)
	}
}

func TestDirectoryListingCacheInvalidationRejectsStaleFill(t *testing.T) {
	cache := newDirectoryListingCache()
	_, epoch, ok := cache.Get("1")
	if ok {
		t.Fatal("unexpected initial cache hit")
	}
	cache.InvalidateAll()
	if cache.SetIfUnchanged("1", epoch, []storage.Entry{{Name: "stale"}}) {
		t.Fatal("stale in-flight fill crossed invalidation epoch")
	}
	if _, _, ok := cache.Get("1"); ok {
		t.Fatal("stale entry became visible")
	}
}

func TestDirectoryListingCacheBounds(t *testing.T) {
	cache := newDirectoryListingCache()
	large := make([]storage.Entry, maxCachedDirectoryListingEntries+1)
	if cache.SetIfUnchanged("1", 0, large) {
		t.Fatal("oversized directory should not be cached")
	}
	if _, _, ok := cache.Get("1"); ok {
		t.Fatal("oversized directory unexpectedly cached")
	}
}
