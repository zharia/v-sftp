package couchbase

import (
	"container/list"
	"sync"
	"time"

	"codelabs.co.zm/v-sftp/internal/storage"
)

const (
	directoryListingCacheCapacity = 512
	directoryListingCacheTTL = time.Second
)

type directoryListingCacheEntry struct {
	key string
	epoch uint64
	expires time.Time
	entries []storage.Entry
}

// directoryListingCache is process-local and strictly disposable. A mutation
// advances the account epoch, invalidating every cached listing for that
// account. Epoch checks prevent an in-flight stale query from repopulating the
// cache after a mutation. The TTL is only a backstop, never the consistency
// mechanism.
type directoryListingCache struct {
	mu sync.Mutex
	items map[string]*list.Element
	lru *list.List
	epochs map[string]uint64
}

func newDirectoryListingCache() *directoryListingCache {
	return &directoryListingCache{
		items: make(map[string]*list.Element),
		lru: list.New(),
		epochs: make(map[string]uint64),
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
	epoch := c.epochs[account]
	element := c.items[key]
	if element == nil {
		return nil, epoch, false
	}
	entry := element.Value.(*directoryListingCacheEntry)
	if entry.epoch != epoch || time.Now().After(entry.expires) {
		c.lru.Remove(element)
		delete(c.items, key)
		return nil, epoch, false
	}
	c.lru.MoveToFront(element)
	return cloneDirectoryEntries(entry.entries), epoch, true
}

func (c *directoryListingCache) SetIfUnchanged(account, directoryID string, epoch uint64, entries []storage.Entry) bool {
	key := directoryListingKey(account, directoryID)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.epochs[account] != epoch {
		return false
	}
	if existing := c.items[key]; existing != nil {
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
	for c.lru.Len() > directoryListingCacheCapacity {
		oldest := c.lru.Back()
		if oldest == nil {
			break
		}
		delete(c.items, oldest.Value.(*directoryListingCacheEntry).key)
		c.lru.Remove(oldest)
	}
	return true
}

func (c *directoryListingCache) InvalidateAccount(account string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.epochs[account]++
	prefix := account + "\x00"
	for key, element := range c.items {
		if len(key) >= len(prefix) && key[:len(prefix)] == prefix {
			c.lru.Remove(element)
			delete(c.items, key)
		}
	}
}
