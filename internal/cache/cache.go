// Package cache provides a small generic in-memory TTL cache shared across
// the gateway (search pages, episode lists, fallback servers, …).
//
// A Cache is safe for concurrent use. A nil *Cache is usable: Get never hits
// and Put is a no-op, so optional caches work on zero-value structs.
package cache

import (
	"sync"
	"time"
)

type entry[T any] struct {
	value   T
	expires time.Time
}

// Cache is a bounded key/value store where every entry expires after a fixed
// TTL. When Put would exceed the bound, expired entries are dropped first and
// then the soonest-expiring entries are evicted.
type Cache[T any] struct {
	mu      sync.Mutex
	ttl     time.Duration
	max     int
	entries map[string]entry[T]
}

// New returns a cache holding at most maxEntries items, each expiring after
// ttl. Values are stored as-is; callers that mutate returned values must copy
// them themselves.
func New[T any](maxEntries int, ttl time.Duration) *Cache[T] {
	if maxEntries < 1 {
		maxEntries = 1
	}
	return &Cache[T]{
		ttl:     ttl,
		max:     maxEntries,
		entries: make(map[string]entry[T]),
	}
}

// Get returns the live value stored under key, or ok=false when the key is
// missing or its entry has expired.
func (c *Cache[T]) Get(key string) (value T, ok bool) {
	if c == nil {
		return value, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return value, false
	}
	if !time.Now().Before(e.expires) {
		delete(c.entries, key)
		return value, false
	}
	return e.value, true
}

// Put stores value under key, resetting its TTL. Re-putting an existing key
// refreshes its expiry, which also moves it to the back of the eviction order.
func (c *Cache[T]) Put(key string, value T) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = entry[T]{value: value, expires: time.Now().Add(c.ttl)}
	if len(c.entries) > c.max {
		c.evictLocked()
	}
}

// Len returns the number of live entries currently stored.
func (c *Cache[T]) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.purgeExpiredLocked()
	return len(c.entries)
}

// purgeExpiredLocked drops entries whose TTL has elapsed.
func (c *Cache[T]) purgeExpiredLocked() {
	now := time.Now()
	for k, e := range c.entries {
		if !now.Before(e.expires) {
			delete(c.entries, k)
		}
	}
}

// evictLocked brings the cache back under its bound: expired entries first,
// then the entries expiring soonest.
func (c *Cache[T]) evictLocked() {
	c.purgeExpiredLocked()
	for len(c.entries) > c.max {
		oldestKey := ""
		oldestExp := time.Time{}
		for k, e := range c.entries {
			if oldestKey == "" || e.expires.Before(oldestExp) {
				oldestKey, oldestExp = k, e.expires
			}
		}
		delete(c.entries, oldestKey)
	}
}

// Group coalesces concurrent calls that share the same key into one: while a
// call for a key is in flight, any other caller for that same key blocks and
// shares its result instead of starting a second one. Pair it with a Cache
// to collapse a cache-miss stampede (many callers missing at once) into a
// single upstream call.
//
// The zero value is ready to use. A Group is safe for concurrent use.
//
// Callers that get coalesced share the call's context: if fn reads a
// context, it is whichever caller started the in-flight call — a different
// (later) caller's own context has no effect on that call.
type Group[T any] struct {
	mu sync.Mutex
	m  map[string]*call[T]
}

type call[T any] struct {
	wg  sync.WaitGroup
	val T
	err error
}

// Do calls fn and returns its result, unless a call for key is already in
// flight, in which case it waits for that call instead and shares its
// result. At most one fn runs at a time per key.
func (g *Group[T]) Do(key string, fn func() (T, error)) (T, error) {
	g.mu.Lock()
	if g.m == nil {
		g.m = make(map[string]*call[T])
	}
	if c, ok := g.m[key]; ok {
		g.mu.Unlock()
		c.wg.Wait()
		return c.val, c.err
	}
	c := &call[T]{}
	c.wg.Add(1)
	g.m[key] = c
	g.mu.Unlock()

	c.val, c.err = fn()
	c.wg.Done()

	g.mu.Lock()
	delete(g.m, key)
	g.mu.Unlock()

	return c.val, c.err
}
