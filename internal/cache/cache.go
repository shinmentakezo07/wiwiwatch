// Package cache provides a small generic in-memory TTL cache shared across
// the gateway (search pages, episode lists, fallback servers, …).
//
// A Cache is safe for concurrent use. A nil *Cache is usable: Get never hits
// and Put is a no-op, so optional caches work on zero-value structs.
package cache

import (
	"container/list"
	"fmt"
	"sync"
	"time"
)

type entry[T any] struct {
	key     string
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
	order   *list.List // entry[*entry[T]], soonest expiry at the front
	entries map[string]*list.Element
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
		order:   list.New(),
		entries: make(map[string]*list.Element, maxEntries),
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
	el, ok := c.entries[key]
	if !ok {
		return value, false
	}
	e := el.Value.(*entry[T])
	if !time.Now().Before(e.expires) {
		c.removeLocked(el)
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
	now := time.Now()
	if el, ok := c.entries[key]; ok {
		e := el.Value.(*entry[T])
		e.value = value
		e.expires = now.Add(c.ttl)
		c.order.MoveToBack(el)
	} else {
		e := &entry[T]{key: key, value: value, expires: now.Add(c.ttl)}
		c.entries[key] = c.order.PushBack(e)
	}
	if len(c.entries) > c.max {
		c.evictLocked(now)
	}
}

// Len returns the number of live entries currently stored.
func (c *Cache[T]) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.purgeExpiredLocked(time.Now())
	return len(c.entries)
}

func (c *Cache[T]) removeLocked(el *list.Element) {
	e := el.Value.(*entry[T])
	delete(c.entries, e.key)
	c.order.Remove(el)
}

// purgeExpiredLocked drops entries whose TTL has elapsed. Entries share one
// fixed TTL and are ordered by expiry, so expired entries are at the front.
func (c *Cache[T]) purgeExpiredLocked(now time.Time) {
	for {
		front := c.order.Front()
		if front == nil {
			return
		}
		e := front.Value.(*entry[T])
		if now.Before(e.expires) {
			return
		}
		c.removeLocked(front)
	}
}

// evictLocked brings the cache back under its bound: expired entries first,
// then the soonest-expiring entries, all from the front in O(1) each.
func (c *Cache[T]) evictLocked(now time.Time) {
	c.purgeExpiredLocked(now)
	for len(c.entries) > c.max {
		front := c.order.Front()
		if front == nil {
			return
		}
		c.removeLocked(front)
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

	// Deferred so a panicking fn still frees the key and releases its waiters;
	// otherwise every later caller for key blocks in wg.Wait forever. Waiters
	// get the error rather than a zero value, and the panic still reaches the
	// caller that ran fn.
	defer func() {
		rec := recover()
		g.mu.Lock()
		delete(g.m, key)
		g.mu.Unlock()
		if rec != nil {
			c.err = fmt.Errorf("cache: call for %q panicked: %v", key, rec)
		}
		c.wg.Done()
		if rec != nil {
			panic(rec)
		}
	}()

	c.val, c.err = fn()
	return c.val, c.err
}
