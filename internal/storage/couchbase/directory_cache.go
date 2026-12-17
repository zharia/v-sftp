package couchbase

import (
	"container/list"
	"sync"
	"time"

	"codelabs.co.zm/v-sftp/internal/storage"
)

const (
	directoryListingCacheCapacity = 512
	maxCachedDirectoryListingEntries = 4096
	maxCachedDirectoryListingEntriesTotal = 16384
	directoryListingCacheTTL = time.Second
)

type directoryListingCacheEntry struct {
	key string
	epoch uint64
	expires time.Time
	entries []storage.Entry
}

// directoryListingCache is process-local and strictly disposable. A mutation
// advances a global epoch and clears the bounded cache. This conservative
// invalidation avoids an unbounded per-account generation table. Epoch checks
// prevent an in-flight stale query from repopulating the cache after mutation.
// The TTL is only a backstop, never the consistency mechanism.
type directoryListingCache struct {
	mu sync.Mutex
	items map[string]*list.Element
	lru *list.List
	epoch uint64
	entryCount int
}

func newDirectoryListingCache() *directoryListingCache {
	return &directoryListingCache{
		items: make(map[string]*list.Element),
		lru: list.New(),
	}
}

func directoryListingKey(account, directoryID string) string {
	return account + "\x00" + directoryID
}

func cloneDirectoryEntries(entries []storage.Entry) []storage.Entry {
	return append([]storage.Entry(nil), entries...)
}

func (c *directoryListingCache) Get(account, directoryID string) ([]storage.Entry, uint64, bool) {
	key := directoryListingKey(account, directoryID)
	c.mu.Lock()
	defer c.mu.Unlock()
	epoch := c.epoch
	element := c.items[key]
	if element == nil {
		return nil, epoch, false
	}
	entry := element.Value.(*directoryListingCacheEntry)
	if entry.epoch != epoch || time.Now().After(entry.expires) {
		c.lru.Remove(element)
		delete(c.items, key)
		c.entryCount -= len(entry.entries)
		return nil, epoch, false
	}
	c.lru.MoveToFront(element)
	return cloneDirectoryEntries(entry.entries), epoch, true
}

func (c *directoryListingCache) SetIfUnchanged(account, directoryID string, epoch uint64, entries []storage.Entry) bool {
	key := directoryListingKey(account, directoryID)
	if len(entries) > maxCachedDirectoryListingEntries { return false }
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.epoch != epoch {
		return false
	}
	if existing := c.items[key]; existing != nil {
		c.entryCount -= len(existing.Value.(*directoryListingCacheEntry).entries)
		c.lru.Remove(existing)
		delete(c.items, key)
	}
	entry := &directoryListingCacheEntry{
		key: key,
		epoch: epoch,
		expires: time.Now().Add(directoryListingCacheTTL),
		entries: cloneDirectoryEntries(entries),
	}
	c.items[key] = c.lru.PushFront(entry)
	c.entryCount += len(entry.entries)
	for c.lru.Len() > directoryListingCacheCapacity || c.entryCount > maxCachedDirectoryListingEntriesTotal {
		oldest := c.lru.Back()
		if oldest == nil {
			break
		}
		oldestEntry := oldest.Value.(*directoryListingCacheEntry)
		c.entryCount -= len(oldestEntry.entries)
		delete(c.items, oldestEntry.key)
		c.lru.Remove(oldest)
	}
	return true
}

func (c *directoryListingCache) InvalidateAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.epoch++
	clear(c.items)
	c.lru.Init()
	c.entryCount = 0
}
