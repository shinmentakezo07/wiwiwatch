package cache

import (
	"sync"
	"testing"
	"time"
)

func TestGetPutExpiry(t *testing.T) {
	c := New[string](10, 40*time.Millisecond)
	if _, ok := c.Get("a"); ok {
		t.Fatal("empty cache should miss")
	}
	c.Put("a", "1")
	if v, ok := c.Get("a"); !ok || v != "1" {
		t.Fatalf("Get(a) = %q, %v", v, ok)
	}
	time.Sleep(60 * time.Millisecond)
	if _, ok := c.Get("a"); ok {
		t.Fatal("expired entry should miss")
	}
	if c.Len() != 0 {
		t.Errorf("expired entry should be dropped on Get, len=%d", c.Len())
	}
	c.Put("b", "2")
	if _, ok := c.Get("b"); !ok {
		t.Fatal("Put after expiry should work")
	}
	c.Put("c", "3")
	time.Sleep(60 * time.Millisecond)
	if c.Len() != 0 {
		t.Errorf("Len should purge expired entries, len=%d", c.Len())
	}
}

func TestPutRefreshesExpiry(t *testing.T) {
	c := New[int](10, 50*time.Millisecond)
	c.Put("k", 1)
	time.Sleep(30 * time.Millisecond)
	c.Put("k", 2) // refresh
	time.Sleep(30 * time.Millisecond)
	if v, ok := c.Get("k"); !ok || v != 2 {
		t.Fatalf("refreshed entry = %v, %v", v, ok)
	}
}

func TestBoundEvictsExpiredThenSoonest(t *testing.T) {
	// 20ms TTL: an expired entry should be preferred over live ones.
	c := New[int](2, 20*time.Millisecond)
	c.Put("old", 1)
	time.Sleep(30 * time.Millisecond)
	c.Put("live1", 2)
	c.Put("live2", 3)
	if c.Len() != 2 {
		t.Fatalf("len = %d, want 2", c.Len())
	}
	if _, ok := c.Get("old"); ok {
		t.Error("expired entry should have been evicted first")
	}
	if _, ok := c.Get("live1"); !ok {
		t.Error("live1 should survive")
	}
	if _, ok := c.Get("live2"); !ok {
		t.Error("live2 should survive")
	}

	// All live: the soonest-expiring entry goes.
	long := New[int](2, time.Hour)
	long.Put("a", 1)
	time.Sleep(5 * time.Millisecond)
	long.Put("b", 2)
	time.Sleep(5 * time.Millisecond)
	long.Put("c", 3)
	if long.Len() != 2 {
		t.Fatalf("len = %d, want 2", long.Len())
	}
	if _, ok := long.Get("a"); ok {
		t.Error("soonest-expiring entry a should have been evicted")
	}
	if _, ok := long.Get("b"); !ok {
		t.Error("b should survive")
	}
	if _, ok := long.Get("c"); !ok {
		t.Error("c should survive")
	}
}

func TestNilCacheIsSafe(t *testing.T) {
	var c *Cache[string]
	if _, ok := c.Get("x"); ok {
		t.Error("nil cache Get should miss")
	}
	c.Put("x", "y")
	if c.Len() != 0 {
		t.Error("nil cache Len should be 0")
	}
}

func TestConcurrentAccess(t *testing.T) {
	c := New[int](64, time.Minute)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				key := string(rune('a' + (i+j)%26))
				c.Put(key, j)
				c.Get(key)
				c.Len()
			}
		}(i)
	}
	wg.Wait()
	if c.Len() > 64 {
		t.Errorf("len = %d exceeds bound", c.Len())
	}
}
