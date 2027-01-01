package cache

import (
	"strconv"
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

func TestPutRefreshesExpiryAndEvictionOrder(t *testing.T) {
	// Refresh under the bound.
	c := New[int](10, 50*time.Millisecond)
	c.Put("k", 1)
	time.Sleep(30 * time.Millisecond)
	c.Put("k", 2) // refresh
	time.Sleep(30 * time.Millisecond)
	if v, ok := c.Get("k"); !ok || v != 2 {
		t.Fatalf("refreshed entry = %v, %v", v, ok)
	}

	// Refresh at capacity must not evict a live entry and must move the
	// refreshed key behind the older one in eviction order.
	capc := New[int](2, time.Hour)
	capc.Put("a", 1)
	capc.Put("b", 2)
	capc.Put("a", 3)
	capc.Put("c", 4)
	if capc.Len() != 2 {
		t.Fatalf("len = %d, want 2", capc.Len())
	}
	if _, ok := capc.Get("a"); !ok {
		t.Error("refreshed entry a should survive")
	}
	if _, ok := capc.Get("b"); ok {
		t.Error("least-recently-written entry b should be evicted")
	}
	if v, ok := capc.Get("c"); !ok || v != 4 {
		t.Errorf("new entry c = %v, %v", v, ok)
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

func BenchmarkCachePutAtCapacity(b *testing.B) {
	c := New[int](500, time.Minute)
	for i := 0; i < 500; i++ {
		c.Put(strconv.Itoa(i), i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		key := strconv.Itoa(i % 500)
		c.Put(key, i)
		if _, ok := c.Get(key); !ok {
			b.Fatal("missing key")
		}
	}
}

func TestGroupDoPanicReleasesKey(t *testing.T) {
	var g Group[int]
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("panic did not reach the caller that ran fn")
			}
		}()
		_, _ = g.Do("k", func() (int, error) { panic("boom") })
	}()

	// A panicking call must not leave the key behind: later Do calls would
	// block forever waiting on a call that already unwound.
	done := make(chan int, 1)
	go func() {
		v, err := g.Do("k", func() (int, error) { return 7, nil })
		if err != nil {
			t.Errorf("Do after panic = %v", err)
		}
		done <- v
	}()
	select {
	case v := <-done:
		if v != 7 {
			t.Errorf("Do after panic = %d, want 7", v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Do blocked: panicking call left its key in the group")
	}
}
