package httpx

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestLimiterBurstAndWait(t *testing.T) {
	l := NewLimiter(100, 2)
	start := time.Now()
	for i := 0; i < 2; i++ {
		if err := l.Wait(context.Background(), "example.test"); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d > 20*time.Millisecond {
		t.Errorf("burst should not wait, took %v", d)
	}
	// Third request waits for a refill (~10ms at 100/s).
	if err := l.Wait(context.Background(), "example.test"); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 5*time.Millisecond {
		t.Errorf("third request should have waited, took %v", d)
	}
}

func TestLimiterSeparateHosts(t *testing.T) {
	l := NewLimiter(1, 1)
	if err := l.Wait(context.Background(), "a.test"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	// Different host has its own bucket, so it returns immediately.
	if err := l.Wait(ctx, "b.test"); err != nil {
		t.Errorf("separate host blocked: %v", err)
	}
}

func TestEnvRateRejectsNonFinite(t *testing.T) {
	for _, v := range []string{"Inf", "+Inf", "-Inf", "NaN", "0", "-1", "bogus"} {
		t.Setenv("UPSTREAM_RPS", v)
		if got := envRate(); got != 8 {
			t.Errorf("UPSTREAM_RPS=%q -> %v, want 8", v, got)
		}
	}
	t.Setenv("UPSTREAM_RPS", "12.5")
	if got := envRate(); got != 12.5 {
		t.Errorf("UPSTREAM_RPS=12.5 -> %v, want 12.5", got)
	}
	if l := NewLimiter(math.Inf(1), 0); l.rate != 8 || l.burst != 8 {
		t.Errorf("NewLimiter(Inf) = rate %v burst %v, want 8/8", l.rate, l.burst)
	}
	if l := NewLimiter(5, math.NaN()); math.IsNaN(l.burst) || l.burst != 5 {
		t.Errorf("NewLimiter(NaN burst) = %v, want 5", l.burst)
	}
}

func TestLimiterEvictsBuckets(t *testing.T) {
	oldMax, oldTTL := limiterMaxBuckets, limiterIdleTTL
	limiterMaxBuckets = 4
	limiterIdleTTL = time.Hour
	defer func() { limiterMaxBuckets, limiterIdleTTL = oldMax, oldTTL }()
	l := NewLimiter(100, 100)
	for _, h := range []string{"a", "b", "c", "d"} {
		if err := l.Wait(context.Background(), h); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	if err := l.Wait(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	if err := l.Wait(context.Background(), "e"); err != nil {
		t.Fatal(err)
	}
	l.mu.Lock()
	_, hasB := l.buckets["b"]
	n := len(l.buckets)
	_, hasA := l.buckets["a"]
	l.mu.Unlock()
	if n != limiterMaxBuckets {
		t.Errorf("buckets = %d, want %d", n, limiterMaxBuckets)
	}
	if hasB {
		t.Error("least-recently-used bucket b was not evicted")
	}
	if !hasA {
		t.Error("recently used bucket a was evicted")
	}
}

func TestLimiterEvictsIdleBuckets(t *testing.T) {
	oldMax, oldTTL := limiterMaxBuckets, limiterIdleTTL
	limiterMaxBuckets = 2
	limiterIdleTTL = 20 * time.Millisecond
	defer func() { limiterMaxBuckets, limiterIdleTTL = oldMax, oldTTL }()
	l := NewLimiter(100, 100)
	if err := l.Wait(context.Background(), "old"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if err := l.Wait(context.Background(), "new"); err != nil {
		t.Fatal(err)
	}
	// Adding a third host hits the cap and sweeps the idle "old" bucket.
	if err := l.Wait(context.Background(), "newest"); err != nil {
		t.Fatal(err)
	}
	l.mu.Lock()
	_, hasOld := l.buckets["old"]
	n := len(l.buckets)
	l.mu.Unlock()
	if hasOld {
		t.Error("idle bucket not evicted")
	}
	if n > limiterMaxBuckets {
		t.Errorf("buckets = %d, want <= %d", n, limiterMaxBuckets)
	}
}

func TestLimiterContextCancel(t *testing.T) {
	l := NewLimiter(0.1, 1)
	if err := l.Wait(context.Background(), "slow.test"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := l.Wait(ctx, "slow.test"); err == nil {
		t.Error("want context error while waiting for refill")
	}
}
