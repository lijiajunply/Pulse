package analytics

import (
	"sync"
	"time"
)

type cacheEntry struct {
	expires time.Time
	body    []byte
	status  int
	headers map[string]string
}

type queryCache struct {
	mu      sync.Mutex
	max     int
	ttl     time.Duration
	entries map[string]cacheEntry
}

func newQueryCache(max int, ttl time.Duration) *queryCache {
	return &queryCache{max: max, ttl: ttl, entries: make(map[string]cacheEntry)}
}

func (c *queryCache) get(key string, now time.Time) (cacheEntry, bool) {
	if c == nil {
		return cacheEntry{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || now.After(e.expires) {
		if ok {
			delete(c.entries, key)
		}
		return cacheEntry{}, false
	}
	return e, true
}

func (c *queryCache) set(key string, value cacheEntry, now time.Time) {
	if c == nil {
		return
	}
	value.expires = now.Add(c.ttl)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= c.max {
		// 简单淘汰：清理过期项；仍满则清空最旧批次（避免无限增长）。
		for k, v := range c.entries {
			if now.After(v.expires) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= c.max {
			c.entries = make(map[string]cacheEntry)
		}
	}
	c.entries[key] = value
}
