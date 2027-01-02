// Package jikan adapts a Jikan-v4-compatible REST API (MyAnimeList data) to
// the gateway's normalized provider API. The original public Jikan API
// (api.jikan.moe) was discontinued on 2026-10-01, so the default base is
// Tenrai (api.tenrai.org/v1), a drop-in Jikan v4 schema successor; override
// with JIKAN_BASE to use a self-hosted Jikan instance. Like anilist, jikan is
// a metadata provider: catalogs, search, posters and episode titles, but no
// playable streams. Playback stays with the streaming providers (aniwatch,
// aniyan, miruro, reanime).
package jikan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"aniwatchproxy/internal/cache"
	"aniwatchproxy/internal/httpx"
	"aniwatchproxy/internal/provider"
)

const DefaultBase = "https://api.tenrai.org/v1"

// Tenrai allows 4 req/s and 120 req/min per IP (self-hosted Jikan has its own
// limits); the catalog prewarm fires a burst of section requests, so retry
// briefly and cap concurrency.
var (
	jikanRetryDelay = 1 * time.Second
	jikanMaxRetries = 2
)

// respCache/respFlight dedupe identical GETs (prewarm + user requests).
var (
	respCache  = cache.New[json.RawMessage](500, 5*time.Minute)
	respFlight cache.Group[json.RawMessage]
)

// Circuit breaker (same shape as miruro's): unified search/catalog fan-out
// waits for every provider, and a blackholed Jikan origin burns the full 20s
// client timeout per call. After breakerThreshold consecutive network
// failures, fail fast until the cooldown allows a probe.
const (
	breakerThreshold = 3
	breakerCooldown  = 5 * time.Minute
)

var (
	errOriginDead = errors.New("origin unreachable — retrying in a few minutes")
	breaker       struct {
		sync.Mutex
		fails     int
		deadUntil time.Time
		probing   bool // half-open probe in flight after cooldown
	}
)

// originAlive reports whether the breaker lets a live call through. Once the
// cooldown elapses it admits exactly one half-open probe; concurrent callers
// stay fast-failed until the probe reports a result.
func originAlive() bool {
	breaker.Lock()
	defer breaker.Unlock()
	if breaker.deadUntil.IsZero() {
		return true
	}
	if time.Now().Before(breaker.deadUntil) {
		return false
	}
	if breaker.probing {
		return false
	}
	breaker.probing = true
	return true
}

// abortProbe releases a half-open probe slot without recording a result (for
// callers cancelled before any HTTP exchange happened).
func abortProbe() {
	breaker.Lock()
	breaker.probing = false
	breaker.Unlock()
}

// markResult tracks consecutive network failures; any completed HTTP
// exchange (even a 429/500) means the origin is reachable. When the threshold
// trips, fails is kept at the threshold so a failed half-open probe re-opens
// the breaker immediately.
func markResult(netErr bool) {
	breaker.Lock()
	defer breaker.Unlock()
	breaker.probing = false
	if !netErr {
		breaker.fails = 0
		breaker.deadUntil = time.Time{}
		return
	}
	breaker.fails++
	if breaker.fails >= breakerThreshold {
		breaker.deadUntil = time.Now().Add(breakerCooldown)
	}
}

type Client struct {
	Base string
	HTTP *http.Client

	sem chan struct{} // caps concurrent upstream calls to stay under the rate limit
}

var (
	sharedOnce   sync.Once
	sharedClient *Client
)

// SharedClient returns the process-wide Jikan client so all callers share
// one concurrency cap, retry policy and response cache.
func SharedClient() *Client {
	sharedOnce.Do(func() { sharedClient = NewClient() })
	return sharedClient
}

func NewClient() *Client {
	base := strings.TrimRight(os.Getenv("JIKAN_BASE"), "/")
	if base == "" {
		base = DefaultBase
	}
	return &Client{Base: base, HTTP: httpx.Client(20 * time.Second), sem: make(chan struct{}, 2)}
}

// GetJSON fetches one Jikan endpoint (path with query) and decodes the
// "data" field into out. Cached 5 min; singleflighted per URL.
func (c *Client) GetJSON(ctx context.Context, path string, out any) error {
	key := c.Base + path
	data, ok := respCache.Get(key)
	if !ok {
		var err error
		data, err = respFlight.Do(key, func() (json.RawMessage, error) {
			if d, ok := respCache.Get(key); ok {
				return d, nil
			}
			d, err := c.fetch(ctx, path)
			if err != nil {
				return nil, err
			}
			respCache.Put(key, d)
			return d, nil
		})
		if err != nil {
			return err
		}
	}
	return json.Unmarshal(data, out)
}

// retryDelay returns how long to wait before retrying a rate-limited request:
// the upstream's Retry-After seconds when present, otherwise jikanRetryDelay.
func retryDelay(header http.Header) time.Duration {
	if v := strings.TrimSpace(header.Get("Retry-After")); v != "" {
		if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second
		}
	}
	return jikanRetryDelay
}

func (c *Client) fetch(ctx context.Context, path string) (json.RawMessage, error) {
	for attempt := 0; ; attempt++ {
		status, header, body, err := c.get(ctx, path)
		if err != nil {
			return nil, err
		}
		if (status == http.StatusTooManyRequests || status == http.StatusForbidden) && attempt < jikanMaxRetries {
			select {
			case <-time.After(retryDelay(header)):
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("jikan: %s", provider.UpstreamError(status, header.Get("Content-Type"), body))
		}
		// Jikan is REST: the body is already the final shape (no GraphQL-style
		// envelope to unwrap), so cache and return it as-is.
		if !json.Valid(body) {
			return nil, fmt.Errorf("jikan: bad JSON response")
		}
		return json.RawMessage(body), nil
	}
}

func (c *Client) get(ctx context.Context, path string) (int, http.Header, []byte, error) {
	if !originAlive() {
		return 0, nil, nil, errOriginDead
	}
	if c.sem != nil {
		select {
		case c.sem <- struct{}{}:
			defer func() { <-c.sem }()
		case <-ctx.Done():
			abortProbe()
			return 0, nil, nil, ctx.Err()
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+path, nil)
	if err != nil {
		abortProbe()
		return 0, nil, nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		markResult(true)
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		markResult(true)
		return 0, nil, nil, err
	}
	markResult(false)
	return resp.StatusCode, resp.Header, body, nil
}
