package httpx

import (
	"context"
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
