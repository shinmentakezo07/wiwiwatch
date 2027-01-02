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
	"time"

	"aniwatchproxy/internal/httpx"
)

const DefaultBase = "https://graphql.anilist.co"

type Client struct {
	Base string
	HTTP *http.Client
}

func NewClient() *Client {
	base := strings.TrimRight(os.Getenv("ANILIST_BASE"), "/")
	if base == "" {
		base = DefaultBase
	}
	return &Client{Base: base, HTTP: httpx.Client(20 * time.Second)}
}

// Query runs one GraphQL request: query string + variables, decoding the
// "data" field into out. HTTP and GraphQL errors are surfaced as errors.
func (c *Client) Query(ctx context.Context, query string, variables map[string]any, out any) error {
	payload, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("anilist: HTTP %d: %s", resp.StatusCode, providerUpstreamError(resp.Header.Get("Content-Type"), body))
	}

	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return fmt.Errorf("anilist: bad JSON: %w", err)
	}
	if len(envelope.Errors) > 0 {
		msgs := make([]string, len(envelope.Errors))
		for i, e := range envelope.Errors {
			msgs[i] = e.Message
		}
		return fmt.Errorf("anilist: %s", strings.Join(msgs, "; "))
	}
	if len(envelope.Data) == 0 {
		return fmt.Errorf("anilist: empty response")
	}
	return json.Unmarshal(envelope.Data, out)
}

func providerUpstreamError(contentType string, body []byte) string {
	ct := strings.ToLower(contentType)
	text := strings.ToLower(string(body))
	if strings.Contains(ct, "text/html") || strings.Contains(text, "<!doctype") || strings.Contains(text, "<html") {
		return "HTML response instead of data"
	}
	return strings.Join(strings.Fields(string(body)), " ")
}
