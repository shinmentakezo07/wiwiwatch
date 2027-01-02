// Package httpx provides HTTP clients with a per-host token-bucket rate
// limiter so upstream metadata endpoints are not hammered by parallel searches.
package httpx

import (
	"context"
	"math"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"
)

// Limiter is a per-host token bucket.
type Limiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	rate    float64 // tokens per second
	burst   float64
}

type bucket struct {
	tokens float64
	last   time.Time
}

// limiterMaxBuckets and limiterIdleTTL bound the per-key bucket map: idle
// buckets are swept and the least-recently-used bucket is evicted when full
// (vars so tests can shorten them).
var (
	limiterMaxBuckets = 4096
	limiterIdleTTL    = 10 * time.Minute
)

func NewLimiter(rate, burst float64) *Limiter {
	if rate <= 0 || math.IsInf(rate, 0) || math.IsNaN(rate) {
		rate = 8
	}
	if burst <= 0 || math.IsInf(burst, 0) || math.IsNaN(burst) {
		burst = rate
	}
	return &Limiter{buckets: map[string]*bucket{}, rate: rate, burst: burst}
}

// evictLocked frees bucket slots when the map is full: idle buckets first,
// then the least-recently-used one.
func (l *Limiter) evictLocked(now time.Time) {
	for h, b := range l.buckets {
		if now.Sub(b.last) > limiterIdleTTL {
			delete(l.buckets, h)
		}
	}
	if len(l.buckets) < limiterMaxBuckets {
		return
	}
	var oldestHost string
	var oldest time.Time
	for h, b := range l.buckets {
		if oldestHost == "" || b.last.Before(oldest) {
			oldestHost, oldest = h, b.last
		}
	}
	if oldestHost != "" {
		delete(l.buckets, oldestHost)
	}
}

// Wait blocks until a token for host is available or ctx is done.
func (l *Limiter) Wait(ctx context.Context, host string) error {
	for {
		l.mu.Lock()
		b := l.buckets[host]
		if b == nil {
			now := time.Now()
			if limiterMaxBuckets > 0 && len(l.buckets) >= limiterMaxBuckets {
				l.evictLocked(now)
			}
			b = &bucket{tokens: l.burst, last: now}
			l.buckets[host] = b
		}
		now := time.Now()
		b.tokens = math.Min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
		b.last = now
		if b.tokens >= 1 {
			b.tokens--
			l.mu.Unlock()
			return nil
		}
		wait := time.Duration((1 - b.tokens) / l.rate * float64(time.Second))
		l.mu.Unlock()
		if wait < time.Millisecond {
			wait = time.Millisecond
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// Default is the process-wide upstream limiter (UPSTREAM_RPS, default 8/s).
var Default = NewLimiter(envRate(), 0)

func envRate() float64 {
	if v := os.Getenv("UPSTREAM_RPS"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 && !math.IsInf(f, 0) && !math.IsNaN(f) {
			return f
		}
	}
	return 8
}

type limitedTransport struct {
	base    http.RoundTripper
	limiter *Limiter
}

func (t *limitedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.limiter.Wait(req.Context(), req.URL.Hostname()); err != nil {
		return nil, err
	}
	return t.base.RoundTrip(req)
}

// NewTransport returns a pooled transport wrapped with the default limiter.
func NewTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 25 * time.Second,
	}
}

// Client returns an http.Client with the given timeout and rate-limited
// transport. Pass 0 for no overall timeout (segments stream).
func Client(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: &limitedTransport{base: NewTransport(), limiter: Default},
	}
}
