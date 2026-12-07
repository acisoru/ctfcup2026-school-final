package conversion

import (
	"container/list"
	"sync"
	"time"
)

const (
	formatRevision     = 1
	cacheCapacity      = 512
	cacheTTL           = 30 * time.Second
	maxCachedSpecBytes = 4 << 10
)

type cacheKey struct {
	group, kind, name string
	src, dst          string
	revision          int
}

type cacheEntry struct {
	key    cacheKey
	mapped mappedSpec
	until  time.Time
}

type cache struct {
	mu       sync.Mutex
	entries  map[cacheKey]*list.Element
	oldest   list.List
	capacity int
	ttl      time.Duration
	now      func() time.Time
}

func newCache(capacity int, ttl time.Duration, now func() time.Time) *cache {
	return &cache{
		entries:  make(map[cacheKey]*list.Element),
		capacity: capacity,
		ttl:      ttl,
		now:      now,
	}
}

func (c *cache) remove(e *list.Element) {
	delete(c.entries, e.Value.(cacheEntry).key)
	c.oldest.Remove(e)
}

func (c *cache) lookup(key cacheKey, input payload) mappedSpec {
	if key.name == "" || len(key.name) > 1024 || len(input.sample) > maxCachedSpecBytes {
		return input.mapTo(key.dst)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	for e := c.oldest.Front(); e != nil && !now.Before(e.Value.(cacheEntry).until); e = c.oldest.Front() {
		c.remove(e)
	}

	if e := c.entries[key]; e != nil {
		return e.Value.(cacheEntry).mapped
	}

	if len(c.entries) == c.capacity {
		c.remove(c.oldest.Front())
	}

	mapped := input.mapTo(key.dst)
	c.entries[key] = c.oldest.PushBack(cacheEntry{
		key:    key,
		mapped: mapped,
		until:  now.Add(c.ttl),
	})
	return mapped
}
