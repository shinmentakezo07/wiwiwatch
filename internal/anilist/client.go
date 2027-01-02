// Package anilist adapts the AniList GraphQL API (graphql.anilist.co) to the
// gateway's normalized provider API. AniList is a metadata provider: it
// supplies top/popular/seasonal catalogs, search, posters, and episode
// listings, but no playable streams. Playback stays with the streaming
// providers (aniwatch, aniyan, miruro, reanime).
package anilist

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"aniwatchproxy/internal/cache"
	"aniwatchproxy/internal/httpx"
)

const DefaultBase = "https://graphql.anilist.co"

// AniList allows ~30 req/min unauthenticated; a burst of parallel home
// sections can trip HTTP 429, so retry briefly before giving up.
var (
	anilistRetryDelay = 800 * time.Millisecond
	anilistMaxRetries = 2
)

// queryCache/queryFlight dedupe identical GraphQL requests across providers
// (e.g. the anilist provider and miruro's catalog ask the same section).
var (
	queryCache  = cache.New[json.RawMessage](500, 5*time.Minute)
	queryFlight cache.Group[json.RawMessage]
)

type Client struct {
	Base string
	HTTP *http.Client

	sem chan struct{} // caps concurrent upstream calls to avoid burst 429s
}

var (
	sharedOnce   sync.Once
	sharedClient *Client
)

// SharedClient returns the process-wide AniList client so all callers share
// one concurrency cap, retry policy and response cache.
func SharedClient() *Client {
	sharedOnce.Do(func() { sharedClient = NewClient() })
	return sharedClient
}

func NewClient() *Client {
	base := strings.TrimRight(os.Getenv("ANILIST_BASE"), "/")
	if base == "" {
		base = DefaultBase
	}
	return &Client{Base: base, HTTP: httpx.Client(20 * time.Second), sem: make(chan struct{}, 2)}
}

// Query runs one GraphQL request: query string + variables, decoding the
// "data" field into out. HTTP and GraphQL errors are surfaced as errors.
func (c *Client) Query(ctx context.Context, query string, variables map[string]any, out any) error {
	payload, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return err
	}
	key := c.Base + "\x00" + string(payload)
	data, ok := queryCache.Get(key)
	if !ok {
		data, err = queryFlight.Do(key, func() (json.RawMessage, error) {
			if d, ok := queryCache.Get(key); ok {
				return d, nil
			}
			d, err := c.fetch(ctx, payload)
			if err != nil {
				return nil, err
			}
			queryCache.Put(key, d)
			return d, nil
		})
		if err != nil {
			return err
		}
	}
	return json.Unmarshal(data, out)
}

func (c *Client) fetch(ctx context.Context, payload []byte) (json.RawMessage, error) {
	for attempt := 0; ; attempt++ {
		status, header, body, err := c.post(ctx, payload)
		if err != nil {
			return nil, err
		}
		if status == http.StatusTooManyRequests && attempt < anilistMaxRetries {
			select {
			case <-time.After(anilistRetryDelay):
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("anilist: HTTP %d: %s", status, providerUpstreamError(header.Get("Content-Type"), body))
		}

		var envelope struct {
			Data   json.RawMessage `json:"data"`
			Errors []struct {
				Message string `json:"message"`
			} `json:"errors"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil {
			return nil, fmt.Errorf("anilist: bad JSON: %w", err)
		}
		if len(envelope.Errors) > 0 {
			msgs := make([]string, len(envelope.Errors))
			for i, e := range envelope.Errors {
				msgs[i] = e.Message
			}
			return nil, fmt.Errorf("anilist: %s", strings.Join(msgs, "; "))
		}
		if len(envelope.Data) == 0 {
			return nil, fmt.Errorf("anilist: empty response")
		}
		return envelope.Data, nil
	}
}

func (c *Client) post(ctx context.Context, payload []byte) (int, http.Header, []byte, error) {
	if c.sem != nil {
		select {
		case c.sem <- struct{}{}:
			defer func() { <-c.sem }()
		case <-ctx.Done():
			return 0, nil, nil, ctx.Err()
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return 0, nil, nil, err
	}
	return resp.StatusCode, resp.Header, body, nil
}

func providerUpstreamError(contentType string, body []byte) string {
	ct := strings.ToLower(contentType)
	text := strings.ToLower(string(body))
	if strings.Contains(ct, "text/html") || strings.Contains(text, "<!doctype") || strings.Contains(text, "<html") {
		return "HTML response instead of data"
	}
	return strings.Join(strings.Fields(string(body)), " ")
}
